// Command depot runs the daily jobs of a small warehouse against the online
// services it works with.
//
//	depot labels FILE   create a shipping label for each parcel in FILE (CSV: order,name,city,grams)
//	depot prices        print the price of every product
//	depot stock         print how many of each product are on hand
//	depot push FILE     send counted quantities to the stock service (CSV: sku,quantity)
//	depot buy FILE      order the products in FILE from the supplier (CSV: sku,quantity)
//	depot weight        print the weight of the whole catalogue
//
// Settings come from the environment: DEPOT_API (the services' address),
// DEPOT_TOKEN and HTTP_PROXY.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
)

const usage = "usage: depot labels FILE | prices | stock | push FILE | buy FILE | weight"

func main() {
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout); err != nil {
		log.Printf("depot: %v", err)
		os.Exit(1)
	}
}

// run carries out one command. getenv is os.Getenv, or a map in the tests.
func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	jobs := map[string]func(context.Context, *client, io.Writer) error{
		"prices": printPrices,
		"stock":  printStock,
		"weight": printWeight,
	}
	fileJobs := map[string]func(context.Context, *client, io.Writer, [][]string) error{
		"labels": createLabels,
		"push":   pushStock,
		"buy":    buy,
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	job, fileJob := jobs[args[0]], fileJobs[args[0]]
	if (job == nil || len(args) != 1) && (fileJob == nil || len(args) != 2) {
		return errors.New(usage)
	}
	c, err := newClient(getenv("DEPOT_API"), getenv("DEPOT_TOKEN"), getenv("HTTP_PROXY"))
	if err != nil {
		return err
	}
	log.Printf("depot %s: start", args[0])
	if job != nil {
		err = job(ctx, c, out)
	} else {
		var rows [][]string
		if rows, err = readRows(args[1]); err == nil {
			err = fileJob(ctx, c, out, rows)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	log.Printf("depot %s: done", args[0])
	return nil
}
