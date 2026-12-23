// The reproducer of this task: runs `depot buy` and checks the order the supplier gets.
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
	const count = 14
	for i := 1; i <= count; i++ {
		lines = append(lines, fmt.Sprintf("D-%04d,%d", i*3, i))
	}
	fmt.Println(depot.RunDepot(dir, "buy", kit.DepotFile(dir, "order.csv", lines)))
	orders, right := depot.Orders(), 0
	if len(orders) != 1 {
		depot.Stop()
		kit.Fail("the supplier got %d orders, expected 1", len(orders))
	}
	for i := 1; i <= count; i++ {
		if orders[0][fmt.Sprintf("D-%04d", i*3)] == i {
			right++
		}
	}
	fmt.Printf("buy: the supplier's order has %d products, expected %d\n", len(orders[0]), count)
	if right != count || len(orders[0]) != count {
		depot.Stop()
		kit.Fail("the supplier did not get what we ordered")
	}
	fmt.Println("ok")
}
