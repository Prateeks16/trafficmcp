package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type stockLevel struct {
	SKU      string
	Quantity int
}

// readStock reads a CSV file with a header line and the columns sku,quantity.
func readStock(r io.Reader) ([]stockLevel, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(rows[0]) != 2 || strings.ToLower(rows[0][0]) != "sku" {
		return nil, errors.New("the first line must be: sku,quantity")
	}
	var levels []stockLevel
	for i, row := range rows[1:] {
		n, err := strconv.Atoi(strings.TrimSpace(row[1]))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("line %d: %q is not a quantity", i+2, row[1])
		}
		levels = append(levels, stockLevel{SKU: strings.TrimSpace(row[0]), Quantity: n})
	}
	return levels, nil
}

func syncStock(ctx context.Context, c *client, out io.Writer, path string, workers int) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	levels, err := readStock(file)
	file.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	jobs := make(chan stockLevel)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for level := range jobs {
				if errs[w] == nil {
					errs[w] = c.putStock(ctx, level)
				}
			}
		})
	}
	for _, level := range levels {
		jobs <- level
	}
	close(jobs)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	_, err = fmt.Fprintf(out, "sent %d stock levels\n", len(levels))
	return err
}

const maxStockTries = 8

// putStock sends one stock level to the warehouse's stock service.
func (c *client) putStock(ctx context.Context, level stockLevel) error {
	body, _ := json.Marshal(map[string]int{"quantity": level.Quantity})
	for try := 1; ; try++ {
		res, err := c.do(ctx, request{method: http.MethodPut, path: "/stock/" + url.PathEscape(level.SKU), body: body})
		if err != nil {
			return err
		}
		switch {
		case res.status >= 200 && res.status < 300:
			return nil
		case res.status == http.StatusTooManyRequests && try < maxStockTries:
			// The stock service takes only so many requests a second. It
			// says how long to wait before the next one.
			if err := sleep(ctx, retryAfter(res.header)); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s: rejected by the stock service", level.SKU)
		}
	}
}

// retryAfter reads a Retry-After header given in seconds.
func retryAfter(h http.Header) time.Duration {
	seconds, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || seconds < 0 {
		return time.Second
	}
	return min(time.Duration(seconds)*time.Second, 30*time.Second)
}
