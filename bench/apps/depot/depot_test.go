package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "t0ken"

// depot runs one job against api and returns what it printed.
func depot(t *testing.T, api string, args ...string) (string, error) {
	t.Helper()
	env := map[string]string{"DEPOT_API": api, "DEPOT_TOKEN": testToken}
	var out bytes.Buffer
	err := run(t.Context(), args, func(key string) string { return env[key] }, &out)
	return out.String(), err
}

func serve(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("%s %s came without the token", r.Method, r.URL)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func csvFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.csv")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"nonsense"}, {"push"}, {"prices", "extra"}} {
		if _, err := depot(t, "http://127.0.0.1:1", args...); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%q: error %v, want the usage", args, err)
		}
	}
}

func TestSettings(t *testing.T) {
	if _, err := newClient("", "t", ""); err == nil {
		t.Error("no error without an address")
	}
	if _, err := newClient("http://x", "", ""); err == nil {
		t.Error("no error without a token")
	}
}

func TestFiles(t *testing.T) {
	rows, err := readRows(csvFile(t, "sku,quantity", "A-1,5", "A-2,0"))
	if err != nil {
		t.Fatal(err)
	}
	items, err := quantities(rows)
	if err != nil || len(items) != 2 || items[0] != (quantity{"A-1", 5}) {
		t.Errorf("quantities = %v, %v", items, err)
	}
	if _, err := quantities([][]string{{"A-1", "many"}}); err == nil {
		t.Error("no error for a wrong quantity")
	}
	list, err := parcels([][]string{{"17", "Ana Lima", "Porto", "800"}})
	if err != nil || len(list) != 1 || list[0] != (parcel{"17", "Ana Lima", "Porto", 800}) {
		t.Errorf("parcels = %v, %v", list, err)
	}
	if _, err := parcels([][]string{{"17", "Ana Lima", "Porto", "0"}}); err == nil {
		t.Error("no error for a weight of 0")
	}
}

func TestEachKeepsTheOrder(t *testing.T) {
	got, err := each([]int{5, 1, 4, 2, 3, 9, 8, 7}, func(n int) (int, error) {
		time.Sleep(time.Duration(n) * time.Millisecond)
		return n * n, nil
	})
	if err != nil || fmt.Sprint(got) != "[25 1 16 4 9 81 64 49]" {
		t.Errorf("each = %v, %v", got, err)
	}
	if _, err := each([]int{1, 2}, func(n int) (int, error) { return 0, fmt.Errorf("no %d", n) }); err == nil {
		t.Error("no error")
	}
}

func TestErrorsAreReported(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { reply(w, http.StatusInternalServerError, nil) })
	if _, err := depot(t, serve(t, mux), "prices"); err == nil {
		t.Error("no error when the services are down")
	}
}

// The carrier moved from /shipments to /v2/shipments.
func TestLabelsReachTheCarrier(t *testing.T) {
	var got []parcel
	mux := http.NewServeMux()
	mux.Handle("/shipments", http.RedirectHandler("/v2/shipments", http.StatusMovedPermanently))
	mux.HandleFunc("GET /v2/shipments", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"shipments": got})
	})
	mux.HandleFunc("POST /v2/shipments", func(w http.ResponseWriter, r *http.Request) {
		var p parcel
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		got = append(got, p)
		reply(w, http.StatusCreated, map[string]string{"tracking": "T" + p.Order})
	})
	out, err := depot(t, serve(t, mux), "labels", csvFile(t, "order,name,city,grams", "17,Ana Lima,Porto,800", "18,Mia Chen,Taipei,90"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (parcel{"17", "Ana Lima", "Porto", 800}) {
		t.Errorf("the carrier got %v", got)
	}
	if !strings.Contains(out, "order 18: tracking number T18") {
		t.Errorf("printed %q", out)
	}
}

func TestPricesTakeOneRequestEach(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"skus": []string{"A", "B", "C"}})
	})
	mux.HandleFunc("GET /prices/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusPermanentRedirect)
			return
		}
		reply(w, http.StatusOK, map[string]any{"cents": 1234})
	})
	out, err := depot(t, serve(t, mux), "prices")
	if err != nil || strings.TrimSpace(out) != "A 12.34\nB 12.34\nC 12.34" {
		t.Errorf("printed %q, error %v", out, err)
	}
	if calls != 3 {
		t.Errorf("%d requests for 3 prices", calls)
	}
}

func TestStockIsCurrent(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"skus": []string{"A", "B"}})
	})
	mux.HandleFunc("GET /stock/{sku}", func(w http.ResponseWriter, r *http.Request) {
		control := strings.ToLower(r.Header.Get("Cache-Control") + r.Header.Get("Pragma"))
		fresh := strings.Contains(control, "no-cache") || strings.Contains(control, "no-store") ||
			strings.Contains(control, "max-age=0") || r.URL.RawQuery != ""
		if r.PathValue("sku") == "B" && !fresh {
			w.Header().Set("X-Cache", "HIT")
			w.Header().Set("Age", "61200")
			reply(w, http.StatusOK, map[string]any{"on_hand": 99})
			return
		}
		w.Header().Set("X-Cache", "MISS")
		reply(w, http.StatusOK, map[string]any{"on_hand": 7})
	})
	out, err := depot(t, serve(t, mux), "stock")
	if err != nil || strings.TrimSpace(out) != "A 7\nB 7" {
		t.Errorf("printed %q, error %v", out, err)
	}
}

func TestPushSendsLockedProductsAgain(t *testing.T) {
	var mu sync.Mutex
	stored := map[string]int{}
	till := map[string]time.Time{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /stock/batch", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []quantity `json:"items"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		var results []map[string]any
		for _, item := range body.Items {
			if strings.HasSuffix(item.SKU, "7") {
				if till[item.SKU].IsZero() {
					till[item.SKU] = time.Now().Add(300 * time.Millisecond)
				}
				if left := time.Until(till[item.SKU]); left > 0 {
					results = append(results, map[string]any{"sku": item.SKU, "status": "locked", "retry_in_ms": left.Milliseconds() + 1})
					continue
				}
			}
			stored[item.SKU] = item.Quantity
			results = append(results, map[string]any{"sku": item.SKU, "status": "stored"})
		}
		reply(w, http.StatusOK, map[string]any{"results": results})
	})
	lines := []string{"sku,quantity"}
	for i := range 60 {
		lines = append(lines, fmt.Sprintf("P-%d,%d", i, i+1))
	}
	if _, err := depot(t, serve(t, mux), "push", csvFile(t, lines...)); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if sku := fmt.Sprintf("P-%d", i); stored[sku] != i+1 {
			t.Errorf("%s: stored %d, want %d", sku, stored[sku], i+1)
		}
	}
}

func TestBuyOrdersTheWholeCart(t *testing.T) {
	carts := map[string]map[string]int{}
	var ordered map[string]int
	cart := func(w http.ResponseWriter, r *http.Request) map[string]int {
		if c, err := r.Cookie("cart"); err == nil && carts[c.Value] != nil {
			return carts[c.Value]
		}
		id := fmt.Sprint("c", len(carts))
		carts[id] = map[string]int{}
		http.SetCookie(w, &http.Cookie{Name: "cart", Value: id, Path: "/"})
		return carts[id]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /supplier/cart/items", func(w http.ResponseWriter, r *http.Request) {
		var item quantity
		json.NewDecoder(r.Body).Decode(&item)
		cart(w, r)[item.SKU] = item.Quantity
		reply(w, http.StatusOK, nil)
	})
	mux.HandleFunc("POST /supplier/cart/checkout", func(w http.ResponseWriter, r *http.Request) {
		ordered = cart(w, r)
		reply(w, http.StatusCreated, map[string]string{"number": "PO-1"})
	})
	if _, err := depot(t, serve(t, mux), "buy", csvFile(t, "sku,quantity", "A,5", "B,2")); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ordered) != "map[A:5 B:2]" {
		t.Errorf("the supplier got the order %v", ordered)
	}
}

func TestWeightMindsTheUnit(t *testing.T) {
	weights := map[string]string{"A": `{"value":500,"unit":"g"}`, "B": `{"value":12,"unit":"kg"}`, "C": `{"value":10,"unit":"lb"}`}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"skus": []string{"A", "B", "C"}})
	})
	mux.HandleFunc("GET /products/{sku}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"weight": json.RawMessage(weights[r.PathValue("sku")])})
	})
	out, err := depot(t, serve(t, mux), "weight")
	if err != nil || strings.TrimSpace(out) != "3 products, 17.0 kg" {
		t.Errorf("printed %q, error %v", out, err)
	}
}
