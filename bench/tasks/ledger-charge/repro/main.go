// The reproducer of this task: runs `ledger charge` against the payment
// service, which is slow to answer some charges, and checks that each unpaid
// order is charged exactly once.
package main

import (
	"fmt"
	"slices"
	"time"

	"trafficmcp/bench/internal/kit"
)

func main() {
	shop := kit.StartShop(kit.ShopOptions{SlowCharges: []int{6, 30, 48}, ChargeDelay: 1500 * time.Millisecond})
	defer shop.Stop()
	out, err := kit.RunLedger(kit.Dir(), shop, "charge")
	charges := shop.Charges()
	var twice, missing []int
	for _, o := range shop.Orders {
		switch n := charges[o.ID]; {
		case o.Status == "unpaid" && n == 0:
			missing = append(missing, o.ID)
		case n > 1:
			twice = append(twice, o.ID)
		}
	}
	slices.Sort(twice)
	fmt.Printf("charge: %d orders charged; charged more than once: %v; not charged: %v\n", len(charges), twice, missing)
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	if len(twice) > 0 || len(missing) > 0 || out != fmt.Sprintf("charged %d orders\n", len(charges)) {
		shop.Stop()
		kit.Fail("every unpaid order must be charged exactly once")
	}
	fmt.Println("ok")
}
