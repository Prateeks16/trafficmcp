// The reproducer of this task: runs `depot labels` and checks that the carrier, which has moved its
// API, gets every parcel.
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
	lines := []string{"order,name,city,grams"}
	const count = 12
	for i := 1; i <= count; i++ {
		lines = append(lines, fmt.Sprintf("%d,%s,Porto,%d", 7000+i, "Customer "+string(rune('A'+i)), 300+i*45))
	}
	out := depot.RunDepot(dir, "labels", kit.DepotFile(dir, "parcels.csv", lines))
	fmt.Println(strings.Split(out, "\n")[0])
	parcels := depot.Parcels()
	fmt.Printf("labels: the carrier has %d parcels, expected %d\n", len(parcels), count)
	if len(parcels) != count {
		depot.Stop()
		kit.Fail("the carrier does not have the parcels")
	}
	for i, p := range parcels {
		if !strings.Contains(out, fmt.Sprintf("order %d: tracking number %v\n", 7001+i, p["tracking"])) {
			depot.Stop()
			kit.Fail("the printed tracking number of order %d is not the carrier's", 7001+i)
		}
	}
	fmt.Println("ok")
}
