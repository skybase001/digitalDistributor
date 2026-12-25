package procurement

import (
	"context"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"

	"time"

	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type job struct {
	g.Intent
	phase, uid, txn string
	version         int64
	created         time.Time
}

func (s *Service) Step(ctx context.Context) (bool, error) {
	if s.Supplier == nil || s.Vault == nil {
		return false, nil
	}
	var j job
	var price, requestID string
	var first *time.Time
	err := s.DB.QueryRow(ctx, `update dd_orders set lease=now()+interval '90 seconds',version=version+1
 where id=(select id from dd_orders where account=$1 and status='PENDING' and due<=now()
 and (lease is null or lease<now()) and ($2 or phase<>'NEW') order by due,id for update skip locked limit 1)
 returning id,phase,coalesce(uid,''),coalesce(txn,''),version,intent::text,qty,max_price::text,supplier_product,first_sent,created,
 coalesce((select request_id from dd_audit where order_id=dd_orders.id and action='CREATE' order by event_id limit 1),intent::text)`, s.Policy.Account, s.Policy.Enabled).
		Scan(&j.Reference, &j.phase, &j.uid, &j.txn, &j.version, &j.UUID, &j.Quantity, &price, &j.ProductID, &first, &j.created, &requestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	j.MaxUnitUSD = decimal.RequireFromString(price)
	if first != nil {
		j.FirstAttempt = *first
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	ctx = logging.WithID(ctx, requestID)
	log := logging.From(ctx).With("order_id", j.Reference, "phase", j.phase)
	log.Info("processing order")
	err = s.process(ctx, j)
	if err != nil {
		log.Error("order processing failed")
	}
	return true, err
}

func (s *Service) process(ctx context.Context, j job) error {
	fresh := j.phase == "NEW"
	var result g.Result
	var err error
	if fresh {
		if time.Since(j.created) > 10*time.Minute {
			return s.finish(ctx, j, "FAILED", "ADMISSION_TIMEOUT", nil, nil)
		}
		var rev int64
		var blocked bool
		if err = s.DB.QueryRow(ctx, "select revision,blocked from dd_wallet where account=$1", s.Policy.Account).Scan(&rev, &blocked); err != nil {
			return err
		}
		if blocked {
			return s.retry(ctx, j, nil)
		}
		p, e := s.Supplier.Product(ctx, j.ProductID)
		if errors.Is(e, g.ErrNotFound) {
			return s.finish(ctx, j, "FAILED", "PRODUCT_UNAVAILABLE", nil, nil)
		}
		if e != nil {
			return s.retry(ctx, j, e)
		}
		if p.Stock == nil || (*p.Stock != -1 && *p.Stock < j.Quantity) {
			return s.finish(ctx, j, "FAILED", "PRODUCT_UNAVAILABLE", nil, nil)
		}
		if p.UnitPrice.GreaterThan(j.MaxUnitUSD) {
			return s.finish(ctx, j, "FAILED", "PRICE_LIMIT_EXCEEDED", nil, nil)
		}
		balance, e := s.Supplier.Balance(ctx)
		if e != nil {
			return s.retry(ctx, j, e)
		}
		if err = s.reserve(ctx, &j, rev, balance); err != nil {
			if errors.Is(err, errFunds) {
				return s.finish(ctx, j, "FAILED", "INSUFFICIENT_BALANCE", nil, nil)
			}
			if errors.Is(err, pgx.ErrNoRows) {
				return s.retry(ctx, j, nil)
			}
			return err
		}
	} else if j.uid == "" {
		// A crashed or timed-out POST may already have charged. Never infer failure from an empty page.
		orders, page, e := s.Supplier.Orders(ctx, 1, 100)
		if e == nil {
			for _, o := range orders {
				if o.Description != j.Reference {
					continue
				}
				if j.uid != "" || o.Quantity != j.Quantity || o.ProductID != j.ProductID {
					return s.finish(ctx, j, "MANUAL_REVIEW", "PURCHASE_UNKNOWN", nil, nil)
				}
				j.uid = o.UID
			}
		}
		if j.uid == "" {
			var blocked bool
			if err := s.DB.QueryRow(ctx, "select blocked from dd_wallet where account=$1", s.Policy.Account).Scan(&blocked); err != nil {
				return err
			}
			if blocked || !s.Policy.Enabled || time.Since(j.FirstAttempt) >= 29*time.Minute {
				return s.finish(ctx, j, "MANUAL_REVIEW", "PURCHASE_UNKNOWN", nil, nil)
			}
			if e != nil || page.Pages > 1 {
				return s.retry(ctx, j, e)
			}
		}
	}
	if j.uid != "" {
		result, err = s.Supplier.Delivery(ctx, j.uid, j.ProductID, j.Quantity)
	} else {
		result, err = s.Supplier.Purchase(ctx, j.Intent)
	}
	if result.UID != "" && j.uid == "" {
		// Keep the upstream reference even if the next detail call is interrupted.
		tag, e := s.DB.Exec(ctx, `update dd_orders set uid=$3,txn=nullif($4,''),phase='POLL',updated=now() where id=$1 and version=$2 and status='PENDING' and lease>now()`, j.Reference, j.version, result.UID, result.Transaction)
		if e != nil || tag.RowsAffected() == 0 {
			return e
		}
		j.uid = result.UID
	}
	if result.Transaction != "" {
		j.txn = result.Transaction
	}
	if err != nil {
		if errors.Is(err, g.ErrMismatch) {
			return s.finish(ctx, j, "MANUAL_REVIEW", "DELIVERY_MISMATCH", nil, nil)
		}
		if fresh && errors.Is(err, g.ErrInsufficientBalance) {
			return s.finish(ctx, j, "FAILED", "INSUFFICIENT_BALANCE", nil, nil)
		}
		if fresh && (errors.Is(err, g.ErrLimit) || errors.Is(err, g.ErrNotFound) || errors.Is(err, g.ErrRejected)) {
			return s.finish(ctx, j, "FAILED", "SUPPLIER_FAILED", nil, nil)
		}
		if time.Since(j.FirstAttempt) > 24*time.Hour {
			return s.finish(ctx, j, "MANUAL_REVIEW", "PURCHASE_UNKNOWN", nil, nil)
		}
		return s.retry(ctx, j, err)
	}
	if result.Status == "PENDING" {
		if time.Since(j.FirstAttempt) > 24*time.Hour {
			return s.finish(ctx, j, "MANUAL_REVIEW", "PURCHASE_UNKNOWN", nil, nil)
		}
		return s.retry(ctx, j, nil)
	}
	// Only the order detail contains the actual total. Never substitute a pre-purchase quote.
	detail, e := s.Supplier.Order(ctx, j.uid)
	if e != nil {
		if time.Since(j.FirstAttempt) > time.Hour {
			return s.finish(ctx, j, "MANUAL_REVIEW", "PURCHASE_UNKNOWN", nil, nil)
		}
		return s.retry(ctx, j, e)
	}
	if detail.ProductID != j.ProductID || detail.Quantity != j.Quantity || detail.UID != j.uid || detail.Total == nil || detail.Description != "" && detail.Description != j.Reference {
		return s.finish(ctx, j, "MANUAL_REVIEW", "DELIVERY_MISMATCH", nil, nil)
	}
	if result.Status == "REFUNDED" && (detail.Refunded || detail.Status == "REFUNDED") {
		return s.finish(ctx, j, "FAILED", "SUPPLIER_REFUNDED", detail.Total, nil)
	}
	if detail.Status != "COMPLETED" || detail.Refunded || result.Status != "COMPLETED" || int64(len(result.Codes)) != j.Quantity {
		return s.finish(ctx, j, "MANUAL_REVIEW", "DELIVERY_MISMATCH", detail.Total, nil)
	}
	sealed := s.Vault.Seal(j.Reference, result.Codes)
	if detail.Total.GreaterThan(j.MaxUnitUSD.Mul(decimal.NewFromInt(j.Quantity))) {
		return s.finish(ctx, j, "MANUAL_REVIEW", "PRICE_LIMIT_EXCEEDED", detail.Total, sealed)
	}
	return s.finish(ctx, j, "SUCCESS", "", detail.Total, sealed)
}

var errFunds = errors.New("insufficient balance")

func (s *Service) reserve(ctx context.Context, j *job, revision int64, balance decimal.Decimal) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var account string
	err = tx.QueryRow(ctx, `update dd_wallet set balance=$3::text::numeric,checked_at=now(),revision=revision+1 where account=$1 and revision=$2 and not blocked returning account`, s.Policy.Account, revision, balance.String()).Scan(&account)
	if err != nil {
		return err
	}
	var held string
	if err = tx.QueryRow(ctx, "select coalesce(sum(held),0)::text from dd_orders where account=$1", account).Scan(&held); err != nil {
		return err
	}
	cost := j.MaxUnitUSD.Mul(decimal.NewFromInt(j.Quantity))
	if balance.Sub(decimal.RequireFromString(held)).Sub(s.Policy.Safety).LessThan(cost) {
		return errFunds
	}
	err = tx.QueryRow(ctx, `update dd_orders set held=$3::text::numeric,phase='SENT',first_sent=clock_timestamp(),updated=now()
 where id=$1 and version=$2 and phase='NEW' and lease>now() returning first_sent`, j.Reference, j.version, cost.String()).Scan(&j.FirstAttempt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) retry(ctx context.Context, j job, cause error) error {
	delay := 3
	var limit *g.RateLimit
	if errors.As(cause, &limit) && limit.Seconds > delay {
		delay = limit.Seconds
	}
	tag, err := s.DB.Exec(ctx, `update dd_orders set uid=nullif($3,''),txn=nullif($4,''),lease=null,updated=now(),
 due=now()+$5::int*interval '1 second',phase=case when $3<>'' then 'POLL' else phase end
 where id=$1 and version=$2 and status='PENDING'`, j.Reference, j.version, j.uid, j.txn, delay)
	if err == nil && tag.RowsAffected() == 1 {
		logging.From(ctx).Info("order retry scheduled", "order_id", j.Reference, "delay_seconds", delay)
	}
	return err
}

func (s *Service) finish(ctx context.Context, j job, status, code string, total *decimal.Decimal, cipher []byte) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "update dd_wallet set revision=revision+1 where account=$1", s.Policy.Account)
	if err != nil {
		return err
	}
	var amount *string
	if total != nil {
		v := total.String()
		amount = &v
	}
	tag, err := tx.Exec(ctx, `update dd_orders set status=$3,phase='DONE',error_code=nullif($4,''),total=$5::text::numeric,ciphertext=$6,key_id=$7,
 uid=nullif($8,''),txn=nullif($9,''),held=case when $3='MANUAL_REVIEW' then greatest(held,coalesce($5::text::numeric,0)) else 0 end,
 lease=null,due=null,updated=now() where id=$1 and version=$2 and status='PENDING'`, j.Reference, j.version, status, code, amount, cipher, s.Vault.Active, j.uid, j.txn)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err = tx.Exec(ctx, `insert into dd_audit(client_id,order_id,request_id,action) select client_id,id,$2,status from dd_orders where id=$1`, j.Reference, logging.ID(ctx)); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	log := logging.From(ctx).With("order_id", j.Reference, "status", status)
	if status == "SUCCESS" {
		log.Info("order completed")
	} else {
		log.Warn("order stopped", "reason", code)
	}
	return nil
}
