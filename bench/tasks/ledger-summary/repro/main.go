// The reproducer of this task: runs `ledger summary` against the shop's API,
// which takes 100 ms for each single order, and checks the time it takes and
// the number of requests it makes.
package main

import (
	"fmt"
	"strings"
	"time"

	"trafficmcp/bench/internal/kit"
)

const (
	maxTime     = 2 * time.Second
	maxRequests = 8
)

func main() {
	shop := kit.StartShop(kit.ShopOptions{OrderDelay: 100 * time.Millisecond})
	defer shop.Stop()
	dir := kit.Dir()
	kit.Build(dir, "ledger") // so the time below does not include building it
	start := time.Now()
	out, err := kit.RunLedger(dir, shop, "summary")
	took := time.Since(start)
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	items, cents := 0, 0
	for _, o := range shop.Orders {
		for _, l := range o.Lines {
			items += l.Quantity
			cents += l.Quantity * l.PriceCents
		}
	}
	want := fmt.Sprintf("orders: %d, items: %d, revenue: %d.%02d", len(shop.Orders), items, cents/100, cents%100)
	fmt.Printf("summary: %q in %.1f s with %d requests to the shop\n", strings.TrimSpace(out), took.Seconds(), shop.OrderCalls())
	if strings.TrimSpace(out) != want {
		shop.Stop()
		kit.Fail("expected %q", want)
	}
	if took > maxTime || shop.OrderCalls() > maxRequests {
		shop.Stop()
		kit.Fail("the summary must take under %v and at most %d requests", maxTime, maxRequests)
	}
	fmt.Println("ok")
}
