package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// products returns the SKUs of all products.
func (c *client) products(ctx context.Context) ([]string, error) {
	var reply struct {
		SKUs []string `json:"skus"`
	}
	err := c.call(ctx, http.MethodGet, "/products", nil, &reply)
	return reply.SKUs, err
}

func printPrices(ctx context.Context, c *client, out io.Writer) error {
	skus, err := c.products(ctx)
	if err != nil {
		return err
	}
	prices, err := each(skus, func(sku string) (int, error) {
		var reply struct {
			Cents int `json:"cents"`
		}
		err := c.call(ctx, http.MethodGet, "/prices/"+url.PathEscape(sku)+"/", nil, &reply)
		return reply.Cents, err
	})
	if err != nil {
		return err
	}
	for i, sku := range skus {
		fmt.Fprintf(out, "%s %d.%02d\n", sku, prices[i]/100, prices[i]%100)
	}
	return nil
}

func printWeight(ctx context.Context, c *client, out io.Writer) error {
	skus, err := c.products(ctx)
	if err != nil {
		return err
	}
	weights, err := each(skus, func(sku string) (float64, error) {
		var reply struct {
			Weight struct {
				Value float64 `json:"value"`
				Unit  string  `json:"unit"`
			} `json:"weight"`
		}
		if err := c.call(ctx, http.MethodGet, "/products/"+url.PathEscape(sku), nil, &reply); err != nil {
			return 0, err
		}
		return inGrams(reply.Weight.Value, reply.Weight.Unit)
	})
	if err != nil {
		return err
	}
	grams := 0.0
	for _, w := range weights {
		grams += w
	}
	_, err = fmt.Fprintf(out, "%d products, %.1f kg\n", len(skus), grams/1000)
	return err
}

// inGrams converts a weight. Suppliers enter weights in the unit they use.
func inGrams(value float64, unit string) (float64, error) {
	switch unit {
	case "g":
		return value, nil
	case "kg":
		return value * 1000, nil
	case "lb":
		return value * 453.59237, nil
	}
	return 0, fmt.Errorf("unknown unit of weight %q", unit)
}
