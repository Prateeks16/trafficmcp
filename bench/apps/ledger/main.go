// Command ledger keeps a small shop's books in step with its online services.
// It exports orders, charges customers, sends stock levels to the warehouse
// and fetches the daily payout report.
//
//	ledger export        print all orders as CSV
//	ledger summary       print the number of orders, items and the revenue
//	ledger charge        charge every unpaid order
//	ledger sync FILE     send the stock levels in FILE (CSV: sku,quantity)
//	ledger report        print yesterday's payout
//	ledger customers     print the customers' names
//	ledger order ID      print one order with its lines
//
// Settings come from the environment: LEDGER_API (the shop API's address),
// LEDGER_TOKEN, LEDGER_WORKERS (requests in flight for sync, default 4) and
// HTTP_PROXY.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
)

const usage = "usage: ledger export | summary | charge | sync FILE | report | customers | order ID"

func main() {
	log.SetFlags(log.LstdFlags)
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout); err != nil {
		log.Printf("ledger: %v", err)
		os.Exit(1)
	}
}

// run carries out one command. getenv is os.Getenv, or a map in the tests.
func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	c, err := newClient(cfg)
	if err != nil {
		return err
	}
	switch {
	case args[0] == "export" && len(args) == 1:
		return exportOrders(ctx, c, out)
	case args[0] == "summary" && len(args) == 1:
		return printSummary(ctx, c, out)
	case args[0] == "charge" && len(args) == 1:
		return chargeUnpaid(ctx, c, out)
	case args[0] == "sync" && len(args) == 2:
		return syncStock(ctx, c, out, args[1], cfg.Workers)
	case args[0] == "report" && len(args) == 1:
		return printReport(ctx, c, out)
	case args[0] == "customers" && len(args) == 1:
		return printCustomers(ctx, c, out)
	case args[0] == "order" && len(args) == 2:
		id, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("order: %q is not an order number", args[1])
		}
		return printOrder(ctx, c, out, id)
	}
	return errors.New(usage)
}
