package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "t0ken"

// ledger runs one command against api and returns what it printed.
func ledger(t *testing.T, api string, args ...string) (string, error) {
	t.Helper()
	env := map[string]string{"LEDGER_API": api, "LEDGER_TOKEN": testToken}
	var out bytes.Buffer
	err := run(t.Context(), args, func(key string) string { return env[key] }, &out)
	return out.String(), err
}

func authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+testToken
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func TestLoadConfig(t *testing.T) {
	for _, test := range []struct {
		env     map[string]string
		workers int
		wrong   bool
	}{
		{map[string]string{"LEDGER_API": "http://x", "LEDGER_TOKEN": "t"}, defaultWorkers, false},
		{map[string]string{"LEDGER_API": "http://x", "LEDGER_TOKEN": "t", "LEDGER_WORKERS": "9"}, 9, false},
		{map[string]string{"LEDGER_API": "http://x", "LEDGER_TOKEN": "t", "LEDGER_WORKERS": "0"}, 0, true},
		{map[string]string{"LEDGER_API": "http://x"}, 0, true},
		{map[string]string{"LEDGER_TOKEN": "t"}, 0, true},
	} {
		cfg, err := loadConfig(func(key string) string { return test.env[key] })
		if (err != nil) != test.wrong {
			t.Errorf("%v: error %v, want error %v", test.env, err, test.wrong)
		}
		if err == nil && cfg.Workers != test.workers {
			t.Errorf("%v: workers %d, want %d", test.env, cfg.Workers, test.workers)
		}
	}
}

func TestMoney(t *testing.T) {
	for cents, want := range map[int]string{0: "0.00", 5: "0.05", 1234: "12.34", -250: "-2.50"} {
		if got := money(cents); got != want {
			t.Errorf("money(%d) = %q, want %q", cents, got, want)
		}
	}
}

func TestTotals(t *testing.T) {
	orders := []order{
		{Lines: []line{{Quantity: 2, PriceCents: 150}, {Quantity: 1, PriceCents: 99}}},
		{Lines: []line{{Quantity: 3, PriceCents: 1000}}},
	}
	if items, cents := totals(orders); items != 6 || cents != 3399 {
		t.Errorf("totals = %d items, %d cents; want 6, 3399", items, cents)
	}
}

func TestReadStock(t *testing.T) {
	levels, err := readStock(strings.NewReader("sku,quantity\nA-1, 4\nB-2,0\n"))
	if err != nil || len(levels) != 2 || levels[0] != (stockLevel{"A-1", 4}) || levels[1] != (stockLevel{"B-2", 0}) {
		t.Errorf("readStock = %v, %v", levels, err)
	}
	if _, err := readStock(strings.NewReader("sku,quantity\nA-1,lots\n")); err == nil {
		t.Error("a quantity that is not a number was accepted")
	}
}

func TestUsage(t *testing.T) {
	if _, err := ledger(t, "http://127.0.0.1:1", "dance"); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("unknown command: error %v, want the usage", err)
	}
}

func TestListOrdersFollowsPaging(t *testing.T) {
	const count = 45
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) || r.URL.Path != "/orders" {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		start := 0
		if after := r.URL.Query().Get("after"); after != "" {
			start, _ = strconv.Atoi(strings.TrimPrefix(after, "cur_"))
		}
		end := min(start+limit, count)
		page := map[string]any{"paging": map[string]string{}}
		var data []map[string]any
		for id := start + 1; id <= end; id++ {
			data = append(data, map[string]any{"id": id, "customer": "C" + strconv.Itoa(id), "status": "paid", "total_cents": 100})
		}
		page["data"] = data
		if end < count {
			page["paging"] = map[string]string{"after": "cur_" + strconv.Itoa(end)}
		}
		reply(w, http.StatusOK, page)
	}))
	defer api.Close()

	out, err := ledger(t, api.URL, "export")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")[1:]
	seen := map[string]bool{}
	for _, row := range rows {
		seen[strings.SplitN(row, ",", 2)[0]] = true
	}
	if len(rows) != count || len(seen) != count {
		t.Errorf("export has %d rows, %d different orders; want %d", len(rows), len(seen), count)
	}
}

func TestReportSkipsTokenOnFileHost(t *testing.T) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "":
			http.Error(w, "only one way of signing a request is allowed", http.StatusBadRequest)
		case r.URL.Query().Get("sig") != "ok":
			http.Error(w, "bad signature", http.StatusForbidden)
		default:
			w.Header().Set("Content-Type", "text/csv")
			fmt.Fprint(w, "date,orders,payout_cents\n2026-12-01,3,4500\n")
		}
	}))
	defer files.Close()
	_, port, _ := net.SplitHostPort(files.Listener.Addr().String())
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		http.Redirect(w, r, "http://localhost:"+port+"/payouts/2026-12-01.csv?sig=ok", http.StatusFound)
	}))
	defer api.Close()

	out, err := ledger(t, api.URL, "report")
	if want := "payout 2026-12-01: 45.00 (3 orders)\n"; out != want || err != nil {
		t.Errorf("report printed %q, error %v; want %q", out, err, want)
	}
}

func TestSyncWaitsWhenAskedToSlowDown(t *testing.T) {
	var mu sync.Mutex
	stored := map[string]int{}
	waitUntil := map[string]time.Time{} // per SKU: when the client was told it may try again
	early := 0
	var blockedUntil time.Time
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) || r.Method != http.MethodPut {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		sku := strings.TrimPrefix(r.URL.Path, "/stock/")
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if now.Before(waitUntil[sku].Add(-50 * time.Millisecond)) {
			early++
		}
		if blockedUntil.IsZero() {
			blockedUntil = now.Add(time.Second)
		}
		if now.Before(blockedUntil) {
			seconds := int(math.Ceil(blockedUntil.Sub(now).Seconds()))
			waitUntil[sku] = now.Add(time.Duration(seconds) * time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			reply(w, http.StatusTooManyRequests, map[string]string{"error": "slow down"})
			return
		}
		var body struct{ Quantity int }
		json.NewDecoder(r.Body).Decode(&body)
		stored[sku] = body.Quantity
		w.WriteHeader(http.StatusNoContent)
	}))
	defer api.Close()

	file := filepath.Join(t.TempDir(), "stock.csv")
	os.WriteFile(file, []byte("sku,quantity\nA,1\nB,2\nC,3\nD,4\nE,5\n"), 0o644)
	out, err := ledger(t, api.URL, "sync", file)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(stored) != 5 || stored["E"] != 5 {
		t.Errorf("stored %v after %q", stored, out)
	}
	if early > 0 {
		t.Errorf("%d requests came before the time the stock service asked for", early)
	}
}

func TestChargeIsNotRepeated(t *testing.T) {
	var mu sync.Mutex
	charges := map[int]int{}
	keys := map[string]bool{}
	slowed := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		if r.URL.Path == "/orders" {
			reply(w, http.StatusOK, map[string]any{"data": []map[string]any{
				{"id": 1, "customer": "A", "status": "paid", "total_cents": 100},
				{"id": 2, "customer": "B", "status": "unpaid", "total_cents": 200},
				{"id": 3, "customer": "C", "status": "unpaid", "total_cents": 300},
			}})
			return
		}
		var body struct {
			OrderID int `json:"order_id"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		key := r.Header.Get("Idempotency-Key")
		mu.Lock()
		if key != "" && keys[key] {
			mu.Unlock()
			reply(w, http.StatusCreated, map[string]any{"order_id": body.OrderID, "replayed": true})
			return
		}
		keys[key] = key != ""
		charges[body.OrderID]++
		slow := body.OrderID == 2 && !slowed
		slowed = slowed || slow
		mu.Unlock()
		if slow { // longer than the client waits for one try
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}
		reply(w, http.StatusCreated, map[string]any{"order_id": body.OrderID})
	}))
	defer api.Close()

	out, err := ledger(t, api.URL, "charge")
	if err != nil || out != "charged 2 orders\n" {
		t.Errorf("charge printed %q, error %v", out, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if charges[2] != 1 || charges[3] != 1 || charges[1] != 0 {
		t.Errorf("charges per order: %v; want one each for orders 2 and 3", charges)
	}
}

func TestSummaryAsksForLines(t *testing.T) {
	const count = 15
	orderFor := func(id int, withLines bool) map[string]any {
		o := map[string]any{"id": id, "customer": "C", "status": "paid", "total_cents": id * 300}
		if withLines {
			o["lines"] = []map[string]any{{"sku": "S", "quantity": id, "price_cents": 300}}
		}
		return o
	}
	var mu sync.Mutex
	requests := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		if !authorized(r) {
			reply(w, http.StatusUnauthorized, nil)
			return
		}
		if r.URL.Path == "/orders" {
			expand := r.URL.Query().Get("expand") == "lines"
			var data []map[string]any
			for id := 1; id <= count; id++ {
				data = append(data, orderFor(id, expand))
			}
			reply(w, http.StatusOK, map[string]any{"data": data, "expandable": []string{"lines"}})
			return
		}
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/orders/"))
		time.Sleep(30 * time.Millisecond)
		reply(w, http.StatusOK, orderFor(id, true))
	}))
	defer api.Close()

	out, err := ledger(t, api.URL, "summary")
	if want := "orders: 15, items: 120, revenue: 360.00\n"; out != want || err != nil {
		t.Errorf("summary printed %q, error %v; want %q", out, err, want)
	}
	if requests > 3 {
		t.Errorf("summary made %d requests for %d orders; want at most 3", requests, count)
	}
}

func TestCustomersUseTheirCharset(t *testing.T) {
	names := "José Álvarez\nZoë Brandt\nSøren Müller\n"
	csvText := "id,name,city\n1,José Álvarez,Málaga\n2,Zoë Brandt,Köln\n3,Søren Müller,Århus\n"
	latin1 := make([]byte, 0, len(csvText))
	for _, r := range csvText {
		latin1 = append(latin1, byte(r))
	}
	for _, test := range []struct {
		contentType string
		body        []byte
	}{
		{"text/csv; charset=iso-8859-1", latin1},
		{"text/csv; charset=utf-8", []byte(csvText)},
	} {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !authorized(r) {
				reply(w, http.StatusUnauthorized, nil)
				return
			}
			w.Header().Set("Content-Type", test.contentType)
			w.Write(test.body)
		}))
		out, err := ledger(t, api.URL, "customers")
		api.Close()
		if out != names || err != nil {
			t.Errorf("%s: printed %q, error %v; want %q", test.contentType, out, err, names)
		}
	}
}
