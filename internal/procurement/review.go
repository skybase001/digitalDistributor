package procurement

import (
	"context"
	"errors"
	"fmt"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"github.com/jackc/pgx/v5/pgxpool"
	"strings"
)

type EvidenceReader interface {
	Order(context.Context, string) (g2bulk.Order, error)
}

// ResumeVerified never creates a purchase. Only a verified original order may be polled.
func ResumeVerified(ctx context.Context, db *pgxpool.Pool, reader EvidenceReader, account, local, uid, actor, ticket string) error {
	if strings.TrimSpace(actor) == "" || strings.TrimSpace(ticket) == "" || local == "" || uid == "" || account == "" {
		return ErrDenied
	}
	proof, err := reader.Order(ctx, uid)
	if err != nil {
		return err
	}
	if proof.UID != uid || proof.Description != local || proof.Total == nil || !proof.Total.IsPositive() {
		return g2bulk.ErrMismatch
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var client string
	err = tx.QueryRow(ctx, `update dd_orders set status='PENDING',phase='POLL',uid=$3,version=version+1,
 updated=now(),due=now(),lease=null,error_code=null
 where id=$1 and account=$2 and status='MANUAL_REVIEW' and (uid is null or uid=$3)
 and supplier_product=$4 and qty=$5 and first_sent is not null and held>0 and error_code='PURCHASE_UNKNOWN'
 returning client_id`, local, account, uid, proof.ProductID, proof.Quantity).Scan(&client)
	if err != nil {
		return errors.New("order not eligible for verified polling")
	}
	_, err = tx.Exec(ctx, `insert into dd_audit(client_id,order_id,request_id,action) values($1,$2,$3,$4)`, client, local, ticket, fmt.Sprintf("RESUME_VERIFIED:%s", actor))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
