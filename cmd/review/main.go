package main

import (
	"context"
	"flag"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/logging"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/repository"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"

	"os"
	"time"
)

func main() {
	logging.Configure("review")
	local := flag.String("order", "", "local order ID")
	uid := flag.String("uid", "", "original supplier order UID")
	actor := flag.String("actor", "", "operator identifier")
	ticket := flag.String("ticket", "", "review evidence reference")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	ctx = logging.WithID(ctx, "")
	if !resume(ctx, *local, *uid, *actor, *ticket) {
		logging.From(ctx).Error("review rejected; check original reference, account, quantity, state and evidence")
		os.Exit(1)
	}
}
func resume(ctx context.Context, local, uid, actor, ticket string) bool {
	account := os.Getenv("G2BULK_ACCOUNT")
	if account == "" || os.Getenv("DATABASE_URL") == "" || os.Getenv("G2BULK_API_KEY") == "" {
		return false
	}
	c := g2bulk.New(os.Getenv("G2BULK_API_KEY"))
	if c.VerifyAccount(ctx, account) != nil {
		logging.From(ctx).Error("supplier verification failed")
		return false
	}
	db, err := repository.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		logging.From(ctx).Error("database unavailable")
		return false
	}
	defer db.Close()
	var original string
	if db.QueryRow(ctx, "select request_id from dd_audit where order_id=$1 and action='CREATE' order by event_id limit 1", local).Scan(&original) == nil {
		reviewID := logging.ID(ctx)
		ctx = logging.WithID(ctx, original)
		logging.From(ctx).Info("review linked", "review_request_id", reviewID)
	}
	if procurement.ResumeVerified(ctx, db, c, account, local, uid, actor, ticket) != nil {
		logging.From(ctx).Warn("order review failed")
		return false
	}
	logging.From(ctx).Info("verified original order queued for polling", "order_id", local)
	return true
}
