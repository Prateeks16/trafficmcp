// The reproducer of this task: runs `ledger sync` with 40 stock levels against
// the warehouse's stock service, which takes 10 requests a second.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"trafficmcp/bench/internal/kit"
)

// maxRefused is what the stock service's owners tolerate in one sync.
const maxRefused = 20

func main() {
	dir := kit.Dir()
	shop := kit.StartShop(kit.ShopOptions{StockPerSec: 10, StockBlock: 2 * time.Second})
	defer shop.Stop()

	var b strings.Builder
	b.WriteString("sku,quantity\n")
	want := map[string]int{}
	for i := 1; i <= 40; i++ {
		sku := fmt.Sprintf("SKU-%04d", i)
		want[sku] = (i * 17) % 50
		fmt.Fprintf(&b, "%s,%d\n", sku, want[sku])
	}
	file := filepath.Join(dir, ".data", "stock.csv")
	os.MkdirAll(filepath.Dir(file), 0o755)
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		kit.Fail("%v", err)
	}

	_, err := kit.RunLedger(dir, shop, "sync", file)
	stock, refused := shop.Stock()
	fmt.Printf("sync: %d of %d stock levels arrived, %d requests refused\n", len(stock), len(want), refused)
	if err != nil {
		shop.Stop()
		kit.Fail("%v", err)
	}
	for sku, n := range want {
		if stock[sku] != n {
			shop.Stop()
			kit.Fail("%s: the stock service has %d, want %d", sku, stock[sku], n)
		}
	}
	if refused > maxRefused {
		shop.Stop()
		kit.Fail("%d requests were refused; the stock service's owners block a key at more than %d", refused, maxRefused)
	}
	fmt.Println("ok")
}
