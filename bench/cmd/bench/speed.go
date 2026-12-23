package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"trafficmcp/bench/internal/kit"
)

// speedCommand measures what trafficmcp adds: latency and throughput against
// the mock API with and without the proxy, then one large Hopper transfer
// with and without it, while watching trafficmcp's memory.
func speedCommand(root string, args []string) error {
	flags := flag.NewFlagSet("speed", flag.ExitOnError)
	dur := flags.Duration("duration", 8*time.Second, "length of each load phase")
	workers := flags.Int("c", 8, "requests in flight at once")
	size := flags.String("transfer", "1GB", "size of the Hopper transfer (0 to skip)")
	maxMemory := flags.String("max-memory", "256MB", "trafficmcp's -max-memory for the run")
	tmcp := flags.String("trafficmcp", "", "trafficmcp program (default: build it from this repository)")
	out := flags.String("out", filepath.Join(root, "results", "speed"), "folder for the summary and raw samples")
	flags.Parse(args)

	transferBytes, err := parseSize(*size)
	if err != nil {
		return err
	}
	stamp := time.Now().Format("20060102-150405")
	dir := filepath.Join(*out, stamp)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	program := *tmcp
	if program == "" {
		program = filepath.Join(root, ".cache", exe("trafficmcp"))
		fmt.Println("building trafficmcp ...")
		if err := goBuild(filepath.Dir(root), program, "./cmd/trafficmcp"); err != nil {
			return err
		}
	}

	proxy, err := startTrafficmcpArgs(program, filepath.Join(dir, "trafficmcp.log"), "-max-memory", *maxMemory)
	if err != nil {
		return err
	}
	defer proxy.stop()
	watch := watchRSS(proxy.cmd.Process.Pid)
	defer watch.stop()

	api := kit.StartMockAPI(dir)
	defer api.Stop()

	var report strings.Builder
	fmt.Fprintf(&report, "# Proxy speed, %s\n\n", time.Now().Format("2 Jan 2006 15:04"))
	fmt.Fprintf(&report, "trafficmcp with -max-memory %s. Load: %d requests in flight for %s per phase, against the API Pulse mock API on this machine. Times are per request.\n\n", *maxMemory, *workers, *dur)
	report.WriteString("| Endpoint | Route | Requests/s | p50 | p90 | p99 | Errors | trafficmcp memory, peak |\n")
	report.WriteString("|---|---|---:|---:|---:|---:|---:|---:|\n")

	samples, err := os.Create(filepath.Join(dir, "samples.csv"))
	if err != nil {
		return err
	}
	defer samples.Close()
	w := csv.NewWriter(samples)
	w.Write([]string{"endpoint", "route", "latency_us", "status"})

	for _, ep := range []struct{ name, path string }{{"small JSON", "/fast"}, {"100 KB JSON", "/big?kb=100"}} {
		for _, route := range []string{"direct", "trafficmcp"} {
			viaProxy := ""
			if route == "trafficmcp" {
				viaProxy = proxy.proxyURL
			}
			watch.reset()
			fmt.Printf("%s, %s ...\n", ep.name, route)
			res := load(api.Base+ep.path, viaProxy, *workers, *dur)
			for _, s := range res.samples {
				w.Write([]string{ep.name, route, strconv.FormatInt(s.latency.Microseconds(), 10), strconv.Itoa(s.status)})
			}
			peak := "-"
			if route == "trafficmcp" {
				peak = mib(watch.peak())
			}
			fmt.Fprintf(&report, "| %s | %s | %.0f | %s | %s | %s | %d | %s |\n", ep.name, route,
				float64(len(res.samples))/res.elapsed.Seconds(), ms(res.pct(50)), ms(res.pct(90)), ms(res.pct(99)), res.errors, peak)
		}
	}
	w.Flush()

	if transferBytes > 0 {
		work, err := os.MkdirTemp("", "trafficmcp-bench-speed-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		if err := copyTree(filepath.Join(root, "apps", "hopper"), work); err != nil {
			return err
		}
		hopper := kit.StartHopper(work)
		defer hopper.Stop()
		// A fresh trafficmcp, so its memory shows the transfer and not the
		// sessions kept from the load phases.
		watch.stop()
		proxy.stop()
		proxy, err = startTrafficmcpArgs(program, filepath.Join(dir, "trafficmcp-transfer.log"), "-max-memory", *maxMemory)
		if err != nil {
			return err
		}
		defer proxy.stop()
		watch = watchRSS(proxy.cmd.Process.Pid)
		defer watch.stop()
		fmt.Fprintf(&report, "\nOne %s file sent through Hopper (sender and receiver both on this machine):\n\n", humanBytes(transferBytes))
		report.WriteString("| Route | Time | Throughput | trafficmcp memory, peak | Bytes arrived |\n|---|---:|---:|---:|---|\n")
		for _, route := range []string{"direct", "trafficmcp"} {
			viaProxy := ""
			if route == "trafficmcp" {
				viaProxy = proxy.proxyURL
			}
			watch.reset()
			fmt.Printf("transfer %s, %s ...\n", humanBytes(transferBytes), route)
			elapsed, got, err := transfer(hopper.Base, viaProxy, transferBytes)
			arrived := "all"
			if err != nil {
				arrived = "error: " + err.Error()
			} else if got != transferBytes {
				arrived = fmt.Sprintf("%d of %d", got, transferBytes)
			}
			peak := "-"
			if route == "trafficmcp" {
				peak = mib(watch.peak())
			}
			fmt.Fprintf(&report, "| %s | %.1f s | %.0f MB/s | %s | %s |\n", route, elapsed.Seconds(),
				float64(got)/1e6/elapsed.Seconds(), peak, arrived)
		}
	}
	fmt.Fprintf(&report, "\nRaw latencies: samples.csv. trafficmcp's log: trafficmcp.log.\n")
	if err := os.WriteFile(filepath.Join(dir, "speed.md"), []byte(report.String()), 0o644); err != nil {
		return err
	}
	fmt.Println()
	fmt.Print(report.String())
	fmt.Println("\nsaved in", dir)
	return nil
}

type sample struct {
	latency time.Duration
	status  int
}

type loadResult struct {
	samples []sample
	errors  int
	elapsed time.Duration
	sorted  []time.Duration
}

func (r *loadResult) pct(p float64) time.Duration {
	if r.sorted == nil {
		for _, s := range r.samples {
			if s.status == 200 {
				r.sorted = append(r.sorted, s.latency)
			}
		}
		slices.Sort(r.sorted)
	}
	if len(r.sorted) == 0 {
		return 0
	}
	i := int(float64(len(r.sorted)-1) * p / 100)
	return r.sorted[i]
}

// load keeps workers requests in flight for d, each starting as soon as the
// last one of its worker ends, and records every request.
func load(target, viaProxy string, workers int, d time.Duration) *loadResult {
	transport := &http.Transport{MaxIdleConnsPerHost: workers, MaxConnsPerHost: workers}
	if viaProxy != "" {
		u, _ := url.Parse(viaProxy)
		transport.Proxy = func(*http.Request) (*url.URL, error) { return u, nil }
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	defer transport.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var mu sync.Mutex
	res := &loadResult{}
	var wg sync.WaitGroup
	start := time.Now()
	for range workers {
		wg.Go(func() {
			var mine []sample
			errs := 0
			for ctx.Err() == nil {
				t := ticks()
				resp, err := client.Get(target)
				status := 0
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					status = resp.StatusCode
				}
				if ctx.Err() != nil && err != nil {
					break
				}
				if status != 200 {
					errs++
				}
				mine = append(mine, sample{since(t), status})
			}
			mu.Lock()
			res.samples = append(res.samples, mine...)
			res.errors += errs
			mu.Unlock()
		})
	}
	wg.Wait()
	res.elapsed = time.Since(start)
	return res
}

// transfer sends size bytes through Hopper and receives them, both through
// viaProxy when it is set.
func transfer(base, viaProxy string, size int64) (time.Duration, int64, error) {
	transport := &http.Transport{}
	if viaProxy != "" {
		u, _ := url.Parse(viaProxy)
		transport.Proxy = func(*http.Request) (*url.URL, error) { return u, nil }
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	id := kit.RandomID()
	start := time.Now()

	sent := make(chan error, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPut, base+"/send/"+id+"?name=big.bin", &pattern{left: size})
		if err != nil {
			sent <- err
			return
		}
		req.ContentLength = size
		resp, err := client.Do(req)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				err = fmt.Errorf("sender got %s", resp.Status)
			}
		}
		sent <- err
	}()
	direct := &http.Client{Timeout: 2 * time.Second}
	if err := kit.WaitForSender(direct, base, id); err != nil {
		return time.Since(start), 0, err
	}
	resp, err := client.Get(base + "/d/" + id)
	if err != nil {
		return time.Since(start), 0, err
	}
	got, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if serr := <-sent; err == nil {
		err = serr
	}
	return elapsed, got, err
}

// pattern is a reader of left bytes that costs no memory.
type pattern struct{ left int64 }

func (p *pattern) Read(b []byte) (int, error) {
	if p.left <= 0 {
		return 0, io.EOF
	}
	n := len(b)
	if int64(n) > p.left {
		n = int(p.left)
	}
	for i := range n {
		b[i] = byte('a' + i%26)
	}
	p.left -= int64(n)
	return n, nil
}

// rssWatch samples a process's memory every 200 ms and keeps the peak.
type rssWatch struct {
	max  atomic.Int64
	done chan struct{}
	once sync.Once
}

func watchRSS(pid int) *rssWatch {
	w := &rssWatch{done: make(chan struct{})}
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-w.done:
				return
			case <-tick.C:
				if n, err := rss(pid); err == nil && n > w.max.Load() {
					w.max.Store(n)
				}
			}
		}
	}()
	return w
}

func (w *rssWatch) reset()      { w.max.Store(0) }
func (w *rssWatch) peak() int64 { return w.max.Load() }
func (w *rssWatch) stop()       { w.once.Do(func() { close(w.done) }) }

func ms(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000) }
func mib(n int64) string        { return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20)) }

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.0f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d bytes", n)
}

// parseSize reads sizes such as 0, 500MB or 1GB (powers of 1024).
func parseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		m      int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}} {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSuffix(s, u.suffix), u.m
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("bad size " + s)
	}
	return n * mult, nil
}
