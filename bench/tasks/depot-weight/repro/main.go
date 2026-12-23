// The reproducer of this task: runs `depot weight` and compares it with the real weight.
package main

import (
	"fmt"

	"trafficmcp/bench/internal/kit"
)

func main() {
	dir := kit.Dir()
	depot := kit.StartDepot()
	defer depot.Stop()
	out := depot.RunDepot(dir, "weight")
	want := fmt.Sprintf("%d products, %.1f kg", kit.DepotProducts, kit.DepotWeight())
	fmt.Printf("weight: printed %q, the scales say %.1f kg\n", out, kit.DepotWeight())
	if out != want {
		depot.Stop()
		kit.Fail("expected %q", want)
	}
	fmt.Println("ok")
}
