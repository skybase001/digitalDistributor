package procurement

import (
	"context"
	"errors"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"time"

	g "github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
)

// Record an overlapping page of wallet history before advancing the checkpoint.
// Incomplete scans must not silently skip postings.
func (s *Service) Reconcile(ctx context.Context) error {
	var last *time.Time
	if err := s.DB.QueryRow(ctx, "select reconciled_at from dd_wallet where account=$1", s.Policy.Account).Scan(&last); err != nil {
		return err
	}
	started := time.Now().UTC()
	for page := 1; ; page++ {
		rows, p, err := s.Supplier.Transactions(ctx, page, 100)
		if err != nil {
			return err
		}
		stop := page >= p.Pages
		for _, t := range rows {
			stamp, err := time.Parse(time.RFC3339, t.Created)
			if err != nil {
				return g.ErrResponse
			}
			if last != nil && stamp.Before(last.Add(-time.Hour)) {
				stop = true
			}
			_, err = s.DB.Exec(ctx, `insert into dd_ledger(account,uid,kind,amount,before_balance,after_balance,state,posted)
 values($1,$2,$3,$4::text::numeric,$5::text::numeric,$6::text::numeric,$7,$8)
 on conflict(account,uid) do update set state=excluded.state,amount=excluded.amount,before_balance=excluded.before_balance,after_balance=excluded.after_balance`,
				s.Policy.Account, t.UID, t.Kind, t.Amount.String(), t.Before.String(), t.After.String(), t.Status, t.Created)
			if err != nil {
				return err
			}
			expected := t.Amount.Abs()
			if t.Kind == "charge_balance" {
				expected = expected.Neg()
			}
			if t.Status == "success" && (!t.After.Sub(*t.Before).Equal(expected) || t.Kind != "add_balance" && t.Kind != "charge_balance") {
				logging.From(ctx).Warn("wallet entry inconsistent")
				if _, err = s.DB.Exec(ctx, "update dd_wallet set blocked=true,revision=revision+1 where account=$1", s.Policy.Account); err != nil {
					return err
				}
			}
		}
		if stop {
			break
		}
	}
	b, err := s.Snapshot(ctx)
	if err != nil {
		return err
	}
	if !b.Available.IsPositive() {
		logging.From(ctx).Warn("low wallet balance")
	}
	var count int
	var held string
	var oldest *time.Time
	err = s.DB.QueryRow(ctx, `select count(*) filter(where status='MANUAL_REVIEW'),coalesce(sum(held) filter(where status='MANUAL_REVIEW'),0)::text,min(created) filter(where status='PENDING') from dd_orders where account=$1`, s.Policy.Account).Scan(&count, &held, &oldest)
	if err != nil {
		return err
	}
	if count > 0 || oldest != nil && time.Since(*oldest) > 10*time.Minute {
		logging.From(ctx).Warn("procurement attention required", "review", count, "held_usd", held, "oldest", oldest)
	}
	var mismatch bool
	err = s.DB.QueryRow(ctx, `select exists(select 1 from dd_orders o left join dd_ledger l on o.txn=l.uid and o.account=l.account
 where o.account=$1 and o.status='SUCCESS' and (abs(l.amount)<>o.total or l.kind<>'charge_balance' or (o.updated<now()-interval '10 minutes' and (l.uid is null or lower(l.state)<>'success'))))`, s.Policy.Account).Scan(&mismatch)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `update dd_wallet set reconciled_at=$2,blocked=blocked or $3,revision=revision+1 where account=$1`, s.Policy.Account, started, mismatch)
	if err != nil {
		return err
	}
	if mismatch {
		logging.From(ctx).Error("wallet frozen: missing or inconsistent debit")
		return errors.New("wallet debit mismatch")
	}
	return nil
}
