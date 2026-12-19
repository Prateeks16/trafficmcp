package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestCaptureSoak(t *testing.T) {
	if os.Getenv("TRAFFICMCP_SOAK") != "1" {
		t.Skip("set TRAFFICMCP_SOAK=1 to run the proxy soak test")
	}
	length := 5 * time.Minute
	if value := os.Getenv("TRAFFICMCP_SOAK_DURATION"); value != "" {
		var err error
		length, err = time.ParseDuration(value)
		if err != nil || length <= 0 {
			t.Fatalf("invalid TRAFFICMCP_SOAK_DURATION %q", value)
		}
	}
	scratch := t.TempDir()
	t.Setenv("APPDATA", scratch)
	t.Setenv("XDG_CONFIG_HOME", scratch)
	t.Setenv("TMP", scratch)
	t.Setenv("TEMP", scratch)
	t.Setenv("TMPDIR", scratch)
	proxyURL, st := soakProxy(t)
	bodies := [][]byte{make([]byte, 128<<10), make([]byte, 512<<10), make([]byte, 3<<20)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		index, _ := strconv.Atoi(r.URL.Query().Get("size"))
		data := bodies[index]
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data)
	}))
	defer upstream.Close()
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	begin := time.Now()
	nextSample := begin
	for n := 0; ; n++ {
		now := time.Now()
		if !now.Before(nextSample) {
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			memory, disk := st.Usage()
			rss, err := processRSS()
			if err != nil {
				t.Fatal(err)
			}
			const mb = 1 << 20
			t.Logf("%3.0fs requests=%d retained=%.1f MiB disk=%.1f MiB heap=%.1f MiB RSS=%.1f MiB",
				now.Sub(begin).Seconds(), n, float64(memory)/mb, float64(disk)/mb, float64(stats.HeapAlloc)/mb, float64(rss)/mb)
			if memory > 64*mb {
				t.Fatalf("retained sessions exceeded 64 MiB: %d", memory)
			}
			if elapsed := now.Sub(begin); elapsed >= length {
				t.Logf("Throughput: %.2f requests/s", float64(n)/elapsed.Seconds())
				return
			}
			nextSample = minTime(nextSample.Add(10*time.Second), begin.Add(length))
		}
		index := n % 2
		if n%9 == 0 {
			index = 2
		}
		address := fmt.Sprintf("%s/?size=%d", upstream.URL, index)
		res, err := client.Post(address, "application/octet-stream", bytes.NewReader(bodies[index]))
		if err != nil {
			t.Fatal(err)
		}
		read, err := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if err != nil || read != int64(len(bodies[index])) {
			t.Fatalf("response: %d bytes, %v", read, err)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func soakProxy(t *testing.T) (*url.URL, *store.Store) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(settings{listen: "127.0.0.1:0", maxMemory: "64MB"}, listener)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		a.closeListeners()
	})
	return &url.URL{Scheme: "http", Host: a.proxyListener.Addr().String()}, a.sessions
}
