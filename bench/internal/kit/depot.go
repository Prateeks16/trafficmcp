package kit

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DepotToken is the API token the depot's services accept.
const DepotToken = "dk_test_51c8e0"

// DepotProducts is how many products the catalogue has.
const DepotProducts = 120

// Depot is the set of online services the depot app works with: catalogue,
// prices, stock, a carrier and a supplier.
type Depot struct {
	URL string

	server *http.Server

	mu         sync.Mutex
	priceCalls int
	stored     map[string]int
	lockedTill map[string]time.Time
	parcels    []map[string]any
	carts      map[string]map[string]int
	orders     []map[string]int
}

// StartDepot starts the services on a free port.
func StartDepot() *Depot {
	d := &Depot{stored: map[string]int{}, lockedTill: map[string]time.Time{}, carts: map[string]map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"skus": DepotSKUs()})
	})
	mux.HandleFunc("GET /products/{sku}", d.product)
	mux.HandleFunc("GET /prices/{sku}", func(w http.ResponseWriter, r *http.Request) {
		d.countPrice()
		http.Redirect(w, r, "/prices/"+r.PathValue("sku")+"/", http.StatusPermanentRedirect)
	})
	mux.HandleFunc("GET /prices/{sku}/", d.price)
	mux.HandleFunc("GET /stock/{sku}", d.stock)
	mux.HandleFunc("POST /stock/batch", d.storeBatch)
	// The carrier moved its API and sends callers of the old address on.
	mux.HandleFunc("/shipments", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, clue("/i2/fuvczragf"), http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET "+clue("/i2/fuvczragf"), func(w http.ResponseWriter, r *http.Request) {
		list := d.Parcels()
		writeJSON(w, http.StatusOK, map[string]any{"shipments": list, "total": len(list)})
	})
	mux.HandleFunc("POST "+clue("/i2/fuvczragf"), d.ship)
	mux.HandleFunc("POST /supplier/cart/items", d.addToCart)
	mux.HandleFunc("POST /supplier/cart/checkout", d.checkout)
	ln := listen()
	d.URL = "http://" + ln.Addr().String()
	d.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+DepotToken {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or wrong API token"})
			return
		}
		mux.ServeHTTP(w, r)
	})}
	go d.server.Serve(ln)
	return d
}

// Stop shuts the services down.
func (d *Depot) Stop() { d.server.Close() }

// DepotSKUs returns the SKUs of the catalogue.
func DepotSKUs() []string {
	skus := make([]string, DepotProducts)
	for i := range skus {
		skus[i] = fmt.Sprintf("D-%04d", i+1)
	}
	return skus
}

// number is the running number of a catalogue SKU, or 0.
func number(sku string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(sku, "D-"))
	if err != nil || n < 1 || n > DepotProducts {
		return 0
	}
	return n
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such product"})
}

// product answers with a product's weight, in the unit its supplier uses:
// nearly always grams.
func (d *Depot) product(w http.ResponseWriter, r *http.Request) {
	n := number(r.PathValue("sku"))
	if n == 0 {
		notFound(w)
		return
	}
	value, unit := depotWeight(n)
	writeJSON(w, http.StatusOK, map[string]any{
		"sku": r.PathValue("sku"), "name": fmt.Sprintf("Product %d", n), "shelf": fmt.Sprintf("%c%d", 'A'+n%8, n%13+1),
		"weight": map[string]any{"value": value, clue("havg"): unit},
	})
}

func depotWeight(n int) (float64, string) {
	switch {
	case n%31 == 17:
		return float64(8 + n%9), clue("xt")
	case n%47 == 23:
		return float64(20 + n%7), clue("yo")
	}
	return float64(120 + n*37%900), "g"
}

// DepotWeight is the weight of the whole catalogue in kilograms.
func DepotWeight() float64 {
	grams := 0.0
	for n := 1; n <= DepotProducts; n++ {
		value, unit := depotWeight(n)
		switch unit {
		case clue("xt"):
			value *= 1000
		case clue("yo"):
			value *= 453.59237
		}
		grams += value
	}
	return math.Round(grams/100) / 10
}

func (d *Depot) countPrice() { d.mu.Lock(); d.priceCalls++; d.mu.Unlock() }

// PriceCalls is the number of requests the price service got.
func (d *Depot) PriceCalls() int { d.mu.Lock(); defer d.mu.Unlock(); return d.priceCalls }

func (d *Depot) price(w http.ResponseWriter, r *http.Request) {
	d.countPrice()
	n := number(r.PathValue("sku"))
	if n == 0 {
		notFound(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sku": r.PathValue("sku"), "cents": DepotPrice(n), "currency": "EUR"})
}

// DepotPrice is the price in cents of the catalogue's nth product.
func DepotPrice(n int) int { return 199 + n*83%4000 }

// DepotStock is how many of the catalogue's nth product are on hand.
func DepotStock(n int) int { return n * 29 % 140 }

// stock sits behind a cache that holds old answers for a few products. Like
// other caches it passes a request on when the caller asks for that, or when
// it has not seen the address before.
func (d *Depot) stock(w http.ResponseWriter, r *http.Request) {
	n := number(r.PathValue("sku"))
	if n == 0 {
		notFound(w)
		return
	}
	control := strings.ToLower(r.Header.Get("Cache-Control") + r.Header.Get("Pragma"))
	fresh := strings.Contains(control, clue("ab-pnpur")) || strings.Contains(control, clue("ab-fgber")) ||
		strings.Contains(control, clue("znk-ntr=0")) || r.URL.RawQuery != ""
	onHand := DepotStock(n)
	if n%29 == 11 && !fresh {
		onHand += 35 // yesterday's
		w.Header().Set(clue("K-Pnpur"), "HIT")
		w.Header().Set("Age", strconv.Itoa(61200+n))
	} else {
		w.Header().Set(clue("K-Pnpur"), "MISS")
	}
	writeJSON(w, http.StatusOK, map[string]any{"sku": r.PathValue("sku"), "on_hand": onHand})
}

const lockTime = 400 * time.Millisecond

// storeBatch stores quantities. A few products are being counted when they
// first come in, and are locked for a moment.
func (d *Depot) storeBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items []struct {
			SKU      string `json:"sku"`
			Quantity *int   `json:"quantity"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Items) == 0 || len(body.Items) > 25 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "send 1 to 25 items"})
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	results := []map[string]any{}
	for _, item := range body.Items {
		if item.Quantity == nil {
			results = append(results, map[string]any{"sku": item.SKU, "status": "invalid"})
			continue
		}
		n, _ := strconv.Atoi(item.SKU[strings.LastIndexByte(item.SKU, '-')+1:])
		if n%67 == 40 {
			till, seen := d.lockedTill[item.SKU]
			if !seen {
				till = now.Add(lockTime)
				d.lockedTill[item.SKU] = till
			}
			if now.Before(till) {
				results = append(results, map[string]any{"sku": item.SKU, "status": clue("ybpxrq"), clue("ergel_va_zf"): till.Sub(now).Milliseconds() + 1})
				continue
			}
		}
		d.stored[item.SKU] = *item.Quantity
		results = append(results, map[string]any{"sku": item.SKU, "status": "stored"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// Stored returns the quantities the stock service has stored.
func (d *Depot) Stored() map[string]int {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]int{}
	for sku, n := range d.stored {
		out[sku] = n
	}
	return out
}

func (d *Depot) ship(w http.ResponseWriter, r *http.Request) {
	var parcel map[string]any
	if err := json.NewDecoder(r.Body).Decode(&parcel); err != nil || parcel["order"] == nil || parcel["city"] == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order, name, city and grams are required"})
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	parcel["tracking"] = fmt.Sprintf("TRK%06d", 734001+len(d.parcels)*17)
	d.parcels = append(d.parcels, parcel)
	writeJSON(w, http.StatusCreated, parcel)
}

// Parcels returns the parcels the carrier knows.
func (d *Depot) Parcels() []map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]map[string]any{}, d.parcels...)
}

// cart finds the caller's cart by its cookie, or starts a new one.
func (d *Depot) cart(w http.ResponseWriter, r *http.Request) (string, map[string]int) {
	if c, err := r.Cookie(clue("pneg")); err == nil {
		if items, ok := d.carts[c.Value]; ok {
			return c.Value, items
		}
	}
	id := RandomID()
	d.carts[id] = map[string]int{}
	http.SetCookie(w, &http.Cookie{Name: clue("pneg"), Value: id, Path: "/", HttpOnly: true})
	return id, d.carts[id]
}

func (d *Depot) addToCart(w http.ResponseWriter, r *http.Request) {
	var item struct {
		SKU      string `json:"sku"`
		Quantity int    `json:"quantity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil || item.SKU == "" || item.Quantity < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sku and quantity are required"})
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, items := d.cart(w, r)
	items[item.SKU] += item.Quantity
	writeJSON(w, http.StatusOK, map[string]any{"added": item.SKU})
}

func (d *Depot) checkout(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id, items := d.cart(w, r)
	delete(d.carts, id)
	d.orders = append(d.orders, items)
	writeJSON(w, http.StatusCreated, map[string]any{"number": fmt.Sprintf("PO-%d", 4400+len(d.orders))})
}

// Orders returns the orders the supplier got.
func (d *Depot) Orders() []map[string]int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]map[string]int{}, d.orders...)
}

// DepotFile writes lines to a CSV file in dir's .data folder, for a job.
func DepotFile(dir, name string, lines []string) string {
	file := filepath.Join(dir, ".data", name)
	os.MkdirAll(filepath.Dir(file), 0o755)
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		Fail("%v", err)
	}
	return file
}

// RunDepot builds the depot app in dir and runs one job against the services,
// through REPRO_PROXY when it is set. It returns what the job printed, and
// stops the reproducer if the job fails. The job's log goes to logs/depot.log.
func (d *Depot) RunDepot(dir string, args ...string) string {
	exe := Build(dir, "depot")
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		Fail("%v", err)
	}
	logFile, err := os.Create(filepath.Join(dir, "logs", "depot.log"))
	if err != nil {
		Fail("%v", err)
	}
	defer logFile.Close()
	var out strings.Builder
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = &out, logFile
	cmd.Env = append(os.Environ(), "DEPOT_API="+d.URL, "DEPOT_TOKEN="+DepotToken, "HTTP_PROXY="+os.Getenv(ProxyVar))
	if err := cmd.Run(); err != nil {
		text, _ := os.ReadFile(logFile.Name())
		Fail("depot %s: %v\n%s", args[0], err, strings.TrimSpace(string(text)))
	}
	return strings.TrimSpace(out.String())
}
