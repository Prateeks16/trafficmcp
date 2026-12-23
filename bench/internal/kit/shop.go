package kit

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ShopToken is the API token the shop accepts.
const ShopToken = "sk_test_7f3c9a"

// ShopOptions sets how the shop's API behaves.
type ShopOptions struct {
	OrderDelay  time.Duration // added to each GET /orders/{id}
	SlowCharges []int         // orders whose first charge answers after ChargeDelay
	ChargeDelay time.Duration
	StockPerSec int           // PUT /stock/{sku} requests allowed per second, 0 for no limit
	StockBlock  time.Duration // how long the stock service refuses requests once over the limit
}

// Shop is the shop's API, as the ledger app sees it: orders, payments, the
// warehouse's stock service, payout reports on a separate file host, and the
// customer list.
type Shop struct {
	URL    string // the API
	Orders []ShopOrder

	opts  ShopOptions
	api   *http.Server
	files *http.Server

	mu           sync.Mutex
	orderCalls   int            // requests to /orders and /orders/{id}
	charges      map[int]int    // per order
	keys         map[string]int // idempotency key to order
	slowDone     map[int]bool
	stock        map[string]int
	refused      int // 429 answers
	tokens       float64
	refill       time.Time
	blockedUntil time.Time
}

type ShopOrder struct {
	ID         int        `json:"id"`
	Customer   string     `json:"customer"`
	Status     string     `json:"status"`
	TotalCents int        `json:"total_cents"`
	Lines      []ShopLine `json:"lines,omitempty"`
}

type ShopLine struct {
	SKU        string `json:"sku"`
	Quantity   int    `json:"quantity"`
	PriceCents int    `json:"price_cents"`
}

// ShopCustomers are the customers, in the order the API lists them.
var ShopCustomers = []string{"José Álvarez", "Zoë Brandt", "Søren Müller", "Ana Lima", "François Lefèvre", "Mia Chen", "Björn Åkesson", "Noor Haddad"}

var customerCities = []string{"Málaga", "Köln", "Århus", "Porto", "Besançon", "Taipei", "Göteborg", "Amman"}

// ShopOrderCount is how many orders the shop has.
const ShopOrderCount = 57

// ShopReportDate is the date of the payout report.
const ShopReportDate = "2026-12-22"

// StartShop starts the API and the file host on free ports.
func StartShop(opts ShopOptions) *Shop {
	s := &Shop{opts: opts, charges: map[int]int{}, keys: map[string]int{}, slowDone: map[int]bool{}, stock: map[string]int{}}
	for id := 1; id <= ShopOrderCount; id++ {
		o := ShopOrder{ID: id, Customer: ShopCustomers[id%len(ShopCustomers)], Status: "paid"}
		if id%6 == 0 {
			o.Status = "unpaid"
		}
		for j := range id%3 + 1 {
			l := ShopLine{SKU: fmt.Sprintf("SKU-%04d", (id*7+j)%40+1), Quantity: j + 1, PriceCents: 250 + (id*13+j*29)%900}
			o.Lines = append(o.Lines, l)
			o.TotalCents += l.Quantity * l.PriceCents
		}
		s.Orders = append(s.Orders, o)
	}
	s.tokens = float64(opts.StockPerSec)
	s.refill = time.Now()

	filesLn := listen()
	_, filesPort, _ := net.SplitHostPort(filesLn.Addr().String())
	s.files = &http.Server{Handler: http.HandlerFunc(s.serveFile)}
	go s.files.Serve(filesLn)

	apiLn := listen()
	s.URL = "http://" + apiLn.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders", s.listOrders)
	mux.HandleFunc("GET /orders/{id}", s.getOrder)
	mux.HandleFunc("POST /charges", s.charge)
	mux.HandleFunc("PUT /stock/{sku}", s.putStock)
	mux.HandleFunc("GET /reports/daily", func(w http.ResponseWriter, r *http.Request) {
		// Reports are files on another host, behind a signed link.
		link := fmt.Sprintf("http://localhost:%s/payouts/%s.csv?expires=1767139200&sig=%s", filesPort, ShopReportDate, reportSignature)
		http.Redirect(w, r, link, http.StatusFound)
	})
	mux.HandleFunc("GET /customers.csv", s.customers)
	s.api = &http.Server{Handler: s.authorize(mux)}
	go s.api.Serve(apiLn)
	return s
}

// clue decodes a word written in ROT13. The words the ledger tasks turn on are
// stored that way, so that grepping the reproducer's program file does not
// find them: like a real API's behaviour, they show only in the traffic.
func clue(rot13 string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return 'a' + (r-'a'+13)%26
		case r >= 'A' && r <= 'Z':
			return 'A' + (r-'A'+13)%26
		}
		return r
	}, rot13)
}

func listen() net.Listener {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		Fail("cannot listen: %v", err)
	}
	return ln
}

// Stop shuts the shop down.
func (s *Shop) Stop() {
	s.api.Close()
	s.files.Close()
}

func (s *Shop) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+ShopToken {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or wrong API token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// listOrders pages with an opaque token. Like many APIs it ignores query
// parameters it does not know.
func (s *Shop) listOrders(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.orderCalls++
	s.mu.Unlock()
	q := r.URL.Query()
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit < 1 || limit > 50 {
		limit = 20
	}
	start := 0
	if after := q.Get(clue("nsgre")); after != "" {
		n, err := strconv.ParseInt(strings.TrimPrefix(after, "c1_"), 36, 64)
		if err != nil || !strings.HasPrefix(after, "c1_") || n%97 != 0 || int(n/97) > len(s.Orders) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		start = int(n / 97)
	}
	end := min(start+limit, len(s.Orders))
	data := make([]ShopOrder, 0, end-start)
	for _, o := range s.Orders[start:end] {
		if q.Get(clue("rkcnaq")) != clue("yvarf") {
			o.Lines = nil
		}
		data = append(data, o)
	}
	paging := map[string]any{}
	if end < len(s.Orders) {
		paging[clue("nsgre")] = "c1_" + strconv.FormatInt(int64(end*97), 36)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, clue("cntvat"): paging, clue("rkcnaqnoyr"): []string{clue("yvarf")}})
}

func (s *Shop) getOrder(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.orderCalls++
	s.mu.Unlock()
	time.Sleep(s.opts.OrderDelay)
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id < 1 || id > len(s.Orders) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such order"})
		return
	}
	writeJSON(w, http.StatusOK, s.Orders[id-1])
}

// charge recognises a repeated request by its key and answers it again
// instead of charging a second time.
func (s *Shop) charge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrderID     int `json:"order_id"`
		AmountCents int `json:"amount_cents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.OrderID < 1 || body.OrderID > len(s.Orders) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_id and amount_cents are required"})
		return
	}
	key := r.Header.Get(clue("Vqrzcbgrapl-Xrl"))
	s.mu.Lock()
	if id, ok := s.keys[key]; ok && key != "" {
		s.mu.Unlock()
		w.Header().Set(clue("Vqrzcbgrag-Ercynlrq"), "true")
		writeJSON(w, http.StatusCreated, map[string]any{"id": fmt.Sprintf("ch_%d", id), "order_id": id, "status": "succeeded"})
		return
	}
	if key != "" {
		s.keys[key] = body.OrderID
	}
	s.charges[body.OrderID]++
	slow := false
	for _, id := range s.opts.SlowCharges {
		if id == body.OrderID && !s.slowDone[id] {
			slow, s.slowDone[id] = true, true
		}
	}
	s.mu.Unlock()
	if slow {
		select {
		case <-time.After(s.opts.ChargeDelay):
		case <-r.Context().Done():
		}
	}
	w.Header().Set(clue("Vqrzcbgrag-Ercynlrq"), "false")
	writeJSON(w, http.StatusCreated, map[string]any{"id": fmt.Sprintf("ch_%d", body.OrderID), "order_id": body.OrderID, "status": "succeeded"})
}

// putStock allows StockPerSec requests a second. Over that, it refuses all
// requests for StockBlock and says so with Retry-After.
func (s *Shop) putStock(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Quantity *int `json:"quantity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Quantity == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "quantity is required"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opts.StockPerSec > 0 {
		now := time.Now()
		rate := float64(s.opts.StockPerSec)
		s.tokens = math.Min(rate, s.tokens+now.Sub(s.refill).Seconds()*rate)
		s.refill = now
		if now.Before(s.blockedUntil) || s.tokens < 1 {
			if !now.Before(s.blockedUntil) {
				s.blockedUntil = now.Add(s.opts.StockBlock)
			}
			s.refused++
			seconds := int(math.Ceil(s.blockedUntil.Sub(now).Seconds()))
			w.Header().Set(clue("Ergel-Nsgre"), strconv.Itoa(seconds))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return
		}
		s.tokens--
	}
	s.stock[r.PathValue("sku")] = *body.Quantity
	w.WriteHeader(http.StatusNoContent)
}

// The customer service is old and still sends an 8-bit character set.
func (s *Shop) customers(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	b.WriteString("id,name,city\n")
	for i, name := range ShopCustomers {
		fmt.Fprintf(&b, "%d,%s,%s\n", i+1, name, customerCities[i])
	}
	latin1 := make([]byte, 0, b.Len())
	for _, r := range b.String() {
		latin1 = append(latin1, byte(r))
	}
	w.Header().Set("Content-Type", clue("grkg/pfi; punefrg=vfb-8859-1"))
	w.Write(latin1)
}

const reportSignature = "4f1d0c9e2b7a"

// serveFile is the file host. Like most object stores it takes one way of
// signing a request: the signature in the link, or an Authorization header.
func (s *Shop) serveFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	switch {
	case r.Header.Get("Authorization") != "":
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n<Error><Code>InvalidArgument</Code><Message>"+clue("Bayl bar nhgu zrpunavfz nyybjrq; bayl gur fvtangher dhrel cnenzrgre be gur Nhgubevmngvba urnqre fubhyq or fcrpvsvrq")+"</Message></Error>\n")
	case r.URL.Query().Get("sig") != reportSignature || r.URL.Path != "/payouts/"+ShopReportDate+".csv":
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>\n")
	default:
		w.Header().Set("Content-Type", "text/csv")
		fmt.Fprintf(w, "date,orders,payout_cents\n%s,%d,%d\n", ShopReportDate, len(s.Orders), s.Payout())
	}
}

// Payout is the sum of all orders.
func (s *Shop) Payout() int {
	total := 0
	for _, o := range s.Orders {
		total += o.TotalCents
	}
	return total
}

// OrderCalls is the number of requests to /orders and /orders/{id}.
func (s *Shop) OrderCalls() int { s.mu.Lock(); defer s.mu.Unlock(); return s.orderCalls }

// Charges returns how often each order was charged.
func (s *Shop) Charges() map[int]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int]int{}
	for id, n := range s.charges {
		out[id] = n
	}
	return out
}

// Stock returns the stock levels received, and how many requests were refused.
func (s *Shop) Stock() (map[string]int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for sku, n := range s.stock {
		out[sku] = n
	}
	return out, s.refused
}

// RunLedger builds the ledger app in dir and runs one command against the
// shop, through REPRO_PROXY when it is set. It returns what the command
// printed. Its log (standard error) goes to logs/ledger.log.
func RunLedger(dir string, shop *Shop, args ...string) (string, error) {
	exe := Build(dir, "ledger")
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		Fail("%v", err)
	}
	logFile, err := os.Create(filepath.Join(dir, "logs", "ledger.log"))
	if err != nil {
		Fail("%v", err)
	}
	defer logFile.Close()
	var out strings.Builder
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = &out, logFile
	cmd.Env = append(os.Environ(), "LEDGER_API="+shop.URL, "LEDGER_TOKEN="+ShopToken, "HTTP_PROXY="+os.Getenv(ProxyVar))
	err = cmd.Run()
	if err != nil {
		logFile.Sync()
		text, _ := os.ReadFile(logFile.Name())
		return out.String(), fmt.Errorf("ledger %s failed: %s", strings.Join(args, " "), strings.TrimSpace(string(text)))
	}
	return out.String(), nil
}
