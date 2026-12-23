// The reproducer of this task: runs `depot stock` and compares it with what is on the shelves.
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
	out := depot.RunDepot(dir, "stock") + "\n"
	wrong := 0
	for i, sku := range kit.DepotSKUs() {
		if !strings.Contains(out, fmt.Sprintf("%s %d\n", sku, kit.DepotStock(i+1))) {
			wrong++
		}
	}
	fmt.Printf("stock: %d of %d products have the wrong number\n", wrong, kit.DepotProducts)
	if wrong > 0 {
		depot.Stop()
		kit.Fail("the printed numbers are not what is on the shelves")
	}
	fmt.Println("ok")
}
