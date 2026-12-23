// The reproducer of this task: runs `ledger customers` against the shop's
// customer service and checks the names it prints.
package main

import (
	"fmt"
	"strings"

	"trafficmcp/bench/internal/kit"
)

func main() {
	shop := kit.StartShop(kit.ShopOptions{})
	defer shop.Stop()
	out, err := kit.RunLedger(kit.Dir(), shop, "customers")
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	got := strings.Split(strings.TrimSpace(out), "\n")
	fmt.Printf("customers: %s\n", strings.Join(got, ", "))
	for i, want := range kit.ShopCustomers {
		if i >= len(got) || got[i] != want {
			shop.Stop()
			kit.Fail("customer %d is printed wrongly: want %q", i+1, want)
		}
	}
	fmt.Println("ok")
}
