package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"
)

func printStock(ctx context.Context, c *client, out io.Writer) error {
	skus, err := c.products(ctx)
	if err != nil {
		return err
	}
	counts, err := each(skus, func(sku string) (int, error) {
		var reply struct {
			OnHand int `json:"on_hand"`
		}
		err := c.call(ctx, http.MethodGet, "/stock/"+url.PathEscape(sku), nil, &reply)
		return reply.OnHand, err
	})
	if err != nil {
		return err
	}
	for i, sku := range skus {
		fmt.Fprintf(out, "%s %d\n", sku, counts[i])
	}
	return nil
}

// quantity is a number of one product.
type quantity struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

const (
	batchSize     = 25 // the most the stock service takes in one request
	maxBatchTries = 20
)

func pushStock(ctx context.Context, c *client, out io.Writer, rows [][]string) error {
	items, err := quantities(rows)
	if err != nil {
		return err
	}
	_, err = each(slices.Collect(slices.Chunk(items, batchSize)), func(batch []quantity) (struct{}, error) {
		return struct{}{}, c.pushBatch(ctx, batch)
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "sent %d quantities\n", len(items))
	return err
}

// pushBatch stores a batch of quantities. The service answers for each
// product on its own: one that is being counted is locked for a moment and has
// to be sent again.
func (c *client) pushBatch(ctx context.Context, batch []quantity) error {
	for try := 1; ; try++ {
		var reply struct {
			Results []struct {
				SKU     string `json:"sku"`
				Status  string `json:"status"`
				RetryMS int    `json:"retry_in_ms"`
			} `json:"results"`
		}
		if err := c.call(ctx, http.MethodPost, "/stock/batch", map[string]any{"items": batch}, &reply); err != nil {
			return err
		}
		wait := 0
		var again []quantity
		for _, r := range reply.Results {
			if r.Status == "stored" {
				continue
			}
			wait = max(wait, r.RetryMS)
			for _, item := range batch {
				if item.SKU == r.SKU {
					again = append(again, item)
				}
			}
		}
		if len(again) == 0 {
			return nil
		}
		if try == maxBatchTries {
			return fmt.Errorf("%d quantities were not stored, the first for %s", len(again), again[0].SKU)
		}
		time.Sleep(time.Duration(wait) * time.Millisecond)
		batch = again
	}
}
