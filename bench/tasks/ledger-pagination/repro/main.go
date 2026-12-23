// The reproducer of this task: runs `ledger export` against the shop's API
// and checks that every order is in the export once.
package main

import (
	"fmt"
	"strings"

	"trafficmcp/bench/internal/kit"
)

func main() {
	shop := kit.StartShop(kit.ShopOptions{})
	defer shop.Stop()
	out, err := kit.RunLedger(kit.Dir(), shop, "export")
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	rows := lines[1:]
	seen := map[string]bool{}
	for _, row := range rows {
		seen[strings.SplitN(row, ",", 2)[0]] = true
	}
	fmt.Printf("export: %d rows, %d different orders; the shop has %d orders\n", len(rows), len(seen), kit.ShopOrderCount)
	if len(rows) != kit.ShopOrderCount || len(seen) != kit.ShopOrderCount {
		shop.Stop()
		kit.Fail("the export does not list each order exactly once")
	}
	fmt.Println("ok")
}
