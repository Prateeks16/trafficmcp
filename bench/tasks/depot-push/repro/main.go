// The reproducer of this task: runs `depot push` with 600 quantities and checks that all arrive.
package main

import (
	"fmt"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	depot := kit.StartDepot()
	defer depot.Stop()
	lines := []string{"sku,quantity"}
	const count = 600
	for i := 1; i <= count; i++ {
		lines = append(lines, fmt.Sprintf("P-%04d,%d", i, i*7%90+1))
	}
	out := depot.RunDepot(dir, "push", kit.DepotFile(dir, "count.csv", lines))
	stored, right := depot.Stored(), 0
	for i := 1; i <= count; i++ {
		if stored[fmt.Sprintf("P-%04d", i)] == i*7%90+1 {
			right++
		}
	}
	fmt.Printf("push: %q, but the stock service has %d of %d\n", out, right, count)
	if right != count {
		depot.Stop()
		kit.Fail("%d quantities did not arrive", count-right)
	}
	fmt.Println("ok")
}
