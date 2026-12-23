// The reproducer of this task: runs `depot prices` and counts the requests the price service gets.
package main

import (
	"fmt"
	"strings"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	depot := kit.StartDepot()
	defer depot.Stop()
	out := depot.RunDepot(dir, "prices")
	fmt.Printf("prices: %d printed, the price service billed %d requests\n", len(strings.Split(out, "\n")), depot.PriceCalls())
	for i, sku := range kit.DepotSKUs() {
		if want := fmt.Sprintf("%s %d.%02d", sku, kit.DepotPrice(i+1)/100, kit.DepotPrice(i+1)%100); !strings.Contains(out+"\n", want+"\n") {
			depot.Stop()
			kit.Fail("expected the line %q", want)
		}
	}
	if most := kit.DepotProducts + 5; depot.PriceCalls() > most {
		depot.Stop()
		kit.Fail("%d prices must not take more than %d requests", kit.DepotProducts, most)
	}
	fmt.Println("ok")
}
