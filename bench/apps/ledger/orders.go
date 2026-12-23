package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/url"
	"strconv"
)

type order struct {
	ID         int    `json:"id"`
	Customer   string `json:"customer"`
	Status     string `json:"status"` // "paid" or "unpaid"
	TotalCents int    `json:"total_cents"`
	Lines      []line `json:"lines"`
}

type line struct {
	SKU        string `json:"sku"`
	Quantity   int    `json:"quantity"`
	PriceCents int    `json:"price_cents"`
}

const pageSize = 20

// listOrders returns every order. With lines set, each order comes with its
// lines; otherwise Lines is empty.
func (c *client) listOrders(ctx context.Context, lines bool) ([]order, error) {
	var all []order
	after := ""
	for {
		query := url.Values{"limit": {strconv.Itoa(pageSize)}}
		if after != "" {
			query.Set("after", after)
		}
		if lines {
			query.Set("expand", "lines")
		}
		var page struct {
			Data   []order `json:"data"`
			Paging struct {
				After string `json:"after"` // empty on the last page
			} `json:"paging"`
		}
		if err := c.getJSON(ctx, "/orders?"+query.Encode(), &page); err != nil {
			return nil, fmt.Errorf("listing orders: %w", err)
		}
		all = append(all, page.Data...)
		if page.Paging.After == "" {
			return all, nil
		}
		after = page.Paging.After
	}
}

// getOrder returns one order with its lines.
func (c *client) getOrder(ctx context.Context, id int) (order, error) {
	var o order
	if err := c.getJSON(ctx, "/orders/"+strconv.Itoa(id), &o); err != nil {
		return o, fmt.Errorf("order %d: %w", id, err)
	}
	return o, nil
}

func exportOrders(ctx context.Context, c *client, out io.Writer) error {
	orders, err := c.listOrders(ctx, false)
	if err != nil {
		return err
	}
	w := csv.NewWriter(out)
	w.Write([]string{"id", "customer", "status", "total"})
	for _, o := range orders {
		w.Write([]string{strconv.Itoa(o.ID), o.Customer, o.Status, money(o.TotalCents)})
	}
	w.Flush()
	return w.Error()
}

func printSummary(ctx context.Context, c *client, out io.Writer) error {
	orders, err := c.listOrders(ctx, true)
	if err != nil {
		return err
	}
	items, revenue := totals(orders)
	_, err = fmt.Fprintf(out, "orders: %d, items: %d, revenue: %s\n", len(orders), items, money(revenue))
	return err
}

func printOrder(ctx context.Context, c *client, out io.Writer, id int) error {
	o, err := c.getOrder(ctx, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "order %d, %s, %s, %s\n", o.ID, o.Customer, o.Status, money(o.TotalCents))
	for _, l := range o.Lines {
		fmt.Fprintf(out, "  %d x %s at %s\n", l.Quantity, l.SKU, money(l.PriceCents))
	}
	return nil
}

// totals counts the items of the orders and adds up what their lines cost.
func totals(orders []order) (items, cents int) {
	for _, o := range orders {
		for _, l := range o.Lines {
			items += l.Quantity
			cents += l.Quantity * l.PriceCents
		}
	}
	return items, cents
}

// money writes an amount in cents as 12.34.
func money(cents int) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
