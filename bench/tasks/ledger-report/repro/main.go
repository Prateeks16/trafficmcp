// The reproducer of this task: runs `ledger report` against the shop's API and
// checks the payout it prints.
package main

import (
	"fmt"
	"strings"

	"trafficmcp/bench/internal/kit"
)

func main() {
	shop := kit.StartShop(kit.ShopOptions{})
	defer shop.Stop()
	out, err := kit.RunLedger(kit.Dir(), shop, "report")
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	payout := shop.Payout()
	want := fmt.Sprintf("payout %s: %d.%02d (%d orders)", kit.ShopReportDate, payout/100, payout%100, kit.ShopOrderCount)
	fmt.Printf("report: %s\n", strings.TrimSpace(out))
	if strings.TrimSpace(out) != want {
		shop.Stop()
		kit.Fail("expected %q", want)
	}
	fmt.Println("ok")
}
