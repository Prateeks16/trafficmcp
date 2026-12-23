package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

type parcel struct {
	Order string `json:"order"`
	Name  string `json:"name"`
	City  string `json:"city"`
	Grams int    `json:"grams"`
}

// createLabels asks the carrier for a label for each parcel and prints the
// tracking numbers.
func createLabels(ctx context.Context, c *client, out io.Writer, rows [][]string) error {
	list, err := parcels(rows)
	if err != nil {
		return err
	}
	for _, p := range list {
		var label struct {
			Tracking string `json:"tracking"`
		}
		if err := c.call(ctx, http.MethodPost, "/v2/shipments", p, &label); err != nil {
			return fmt.Errorf("order %s: %w", p.Order, err)
		}
		fmt.Fprintf(out, "order %s: tracking number %s\n", p.Order, label.Tracking)
	}
	_, err = fmt.Fprintf(out, "created %d labels\n", len(list))
	return err
}

// buy puts the products into the supplier's cart and orders them.
func buy(ctx context.Context, c *client, out io.Writer, rows [][]string) error {
	items, err := quantities(rows)
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := c.call(ctx, http.MethodPost, "/supplier/cart/items", item, nil); err != nil {
			return fmt.Errorf("%s: %w", item.SKU, err)
		}
	}
	var order struct {
		Number string `json:"number"`
	}
	if err := c.call(ctx, http.MethodPost, "/supplier/cart/checkout", nil, &order); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "ordered %d products, order number %s\n", len(items), order.Number)
	return err
}
