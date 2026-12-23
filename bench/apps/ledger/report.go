package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

func printReport(ctx context.Context, c *client, out io.Writer) error {
	res, err := c.do(ctx, request{method: http.MethodGet, path: "/reports/daily"})
	if err != nil {
		return fmt.Errorf("report download failed: %w", err)
	}
	if res.status != http.StatusOK {
		return fmt.Errorf("report download failed: %d %s", res.status, http.StatusText(res.status))
	}
	// The report is CSV: date,orders,payout_cents
	rows, err := csv.NewReader(strings.NewReader(string(res.body))).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[1]) != 3 {
		return errors.New("the report is not in the expected form")
	}
	orders, err1 := strconv.Atoi(rows[1][1])
	cents, err2 := strconv.Atoi(rows[1][2])
	if err1 != nil || err2 != nil {
		return errors.New("the report is not in the expected form")
	}
	_, err = fmt.Fprintf(out, "payout %s: %s (%d orders)\n", rows[1][0], money(cents), orders)
	return err
}
