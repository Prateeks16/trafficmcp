package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// chargeTimeout is how long one try of a charge may take.
const chargeTimeout = time.Second

func chargeUnpaid(ctx context.Context, c *client, out io.Writer) error {
	orders, err := c.listOrders(ctx, false)
	if err != nil {
		return err
	}
	charged := 0
	for _, o := range orders {
		if o.Status != "unpaid" {
			continue
		}
		if err := c.charge(ctx, o); err != nil {
			return err
		}
		charged++
	}
	_, err = fmt.Fprintf(out, "charged %d orders\n", charged)
	return err
}

// charge asks the payment service to charge an order's total.
func (c *client) charge(ctx context.Context, o order) error {
	body, _ := json.Marshal(map[string]int{"order_id": o.ID, "amount_cents": o.TotalCents})
	// do may send the charge more than once. The same key on every try lets
	// the payment service see that it is the same charge.
	header := http.Header{}
	header.Set("Idempotency-Key", fmt.Sprintf("order-%d", o.ID))
	res, err := c.do(ctx, request{method: http.MethodPost, path: "/charges", body: body, header: header, timeout: chargeTimeout})
	if err != nil {
		return fmt.Errorf("charging order %d: %w", o.ID, err)
	}
	if res.status != http.StatusCreated && res.status != http.StatusOK {
		return fmt.Errorf("charging order %d: %s", o.ID, http.StatusText(res.status))
	}
	return nil
}
