package main

import (
	"context"
	"flag"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/procurement"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/repository"
	"github.com/SKYWALKER-STAR/digitalDistributor/internal/supplier/g2bulk"
	"log/slog"
	"os"
	"time"
)

func main() {
	local := flag.String("order", "", "local order ID")
	uid := flag.String("uid", "", "original supplier order UID")
	actor := flag.String("actor", "", "operator identifier")
	ticket := flag.String("ticket", "", "review evidence reference")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if !resume(ctx, *local, *uid, *actor, *ticket) {
		slog.Error("review rejected; check original reference, account, quantity, state and evidence")
		os.Exit(1)
	}
	slog.Info("verified original order queued for polling", "order", *local)
}
func resume(ctx context.Context, local, uid, actor, ticket string) bool {
	account := os.Getenv("G2BULK_ACCOUNT")
	if account == "" || os.Getenv("DATABASE_URL") == "" || os.Getenv("G2BULK_API_KEY") == "" {
		return false
	}
	c := g2bulk.New(os.Getenv("G2BULK_API_KEY"))
	if c.VerifyAccount(ctx, account) != nil {
		return false
	}
	db, err := repository.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return false
	}
	defer db.Close()
	return procurement.ResumeVerified(ctx, db, c, account, local, uid, actor, ticket) == nil
}
