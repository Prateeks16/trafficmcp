package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
)

// example is "trafficmcp example", for somebody who has just installed this. A
// made-up shop takes one order and refuses another, and the user gets to find
// out why. It is plain HTTP on this machine, so it needs no certificate.
//
// It uses the trafficmcp that runs, which can be one that an agent has started.
// Without one, it runs its own until Ctrl-C.
func example(ctx context.Context, args []string, out io.Writer) error {
	var s settings
	flags := flag.NewFlagSet("example", flag.ExitOnError)
	flags.StringVar(&s.listen, "listen", defaultListen, "`address` of the proxy")
	flags.StringVar(&s.api, "api", defaultAPI, "`address` of the web UI, the API and the MCP server")
	parse(flags, args)

	apiListener, err := loopback.Listen(s.api)
	if err != nil {
		if !loopback.IsLoopback(s.api) {
			return fmt.Errorf("-api: %w", err)
		}
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, notOurs := mcp.NewForwarder(checkCtx, "http://"+s.api+"/mcp"); notOurs != nil {
			return fmt.Errorf("-api: %w, and no trafficmcp answers there: %w", err, notOurs)
		}
		return showExample(ctx, s.listen, s.api, out)
	}

	app, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	defer app.closeListeners()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- app.serve(ctx) }()
	err = showExample(ctx, app.proxyListener.Addr().String(), apiListener.Addr().String(), out)
	if err != nil {
		cancel()
		return errors.Join(err, <-stopped)
	}
	fmt.Fprintln(out, "\ntrafficmcp runs until you press Ctrl-C.")
	return <-stopped
}

// An order is what the program of the example sends. The type of Quantity is
// open, because that is where its mistake is.
type order struct {
	Product  string `json:"product"`
	Quantity any    `json:"quantity"`
}

// exampleShop is a server with an error message that helps nobody, like many.
func exampleShop() http.Handler {
	answer := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, `{"products":[{"id":"lamp","price":29.9},{"id":"notebook","price":4.5}]}`)
	})
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var wanted order
		err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&wanted)
		if _, isNumber := wanted.Quantity.(float64); err != nil || !isNumber {
			answer(w, http.StatusBadRequest, `{"error":"invalid order"}`)
			return
		}
		answer(w, http.StatusCreated, `{"id":"order-1","status":"confirmed"}`)
	})
	return mux
}

// showExample sends the requests through the proxy, and says what to do next.
func showExample(ctx context.Context, proxyAddr, apiAddr string, out io.Writer) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	shop := &http.Server{Handler: exampleShop(), ReadHeaderTimeout: 10 * time.Second}
	go shop.Serve(listener)
	defer shop.Close()

	shopAddr := listener.Addr().String()
	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr})}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second}
	send := func(method, path, body string) error {
		req, err := http.NewRequestWithContext(ctx, method, "http://"+shopAddr+path, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer made-up-key-of-the-example")
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("cannot send the example through the proxy at %s: %w\nIf your trafficmcp has another proxy address, name it with -listen. A breakpoint, a rule or a simulated network can stop the example too", proxyAddr, err)
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	for _, body := range []string{`{"product":"lamp","quantity":2}`, `{"product":"lamp","quantity":"2"}`} {
		if err := send("GET", "/products", ""); err != nil {
			return err
		}
		if err := send("POST", "/orders", body); err != nil {
			return err
		}
	}
	good, bad, err := exampleOrders(ctx, apiAddr, shopAddr)
	if err != nil {
		return err
	}

	key := "Ctrl"
	if runtime.GOOS == "darwin" {
		key = "Cmd" // Ctrl and a click is a right click there
	}
	// "mcp install" is for the usual address only.
	connect := `Run "trafficmcp mcp install" and restart it.`
	if apiAddr != defaultAPI {
		connect = "Connect it to http://" + apiAddr + "/mcp, as this trafficmcp does not have the usual address."
	}
	fmt.Fprintf(out, `A small program has sent two orders to a made-up shop on this machine.
The shop took request #%d. It refused #%d with status 400, and its answer says
only "invalid order". Find out why:

  With your agent, ask:
    Use trafficmcp to find out why the last order failed.

  In the web UI, open http://%s/, go to the Log, click on #%d,
  and then on #%d while you hold %s.

Is your agent not connected yet? %s
`, good, bad, apiAddr, bad, good, key, connect)
	return nil
}

// exampleOrders finds the two orders among the captured requests. They can get
// there a moment after their answer.
func exampleOrders(ctx context.Context, apiAddr, shopAddr string) (good, bad uint64, err error) {
	address := "http://" + apiAddr + "/api/sessions?filter=" + url.QueryEscape("method:POST /orders")
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	for {
		var list struct {
			Rows []struct {
				ID     uint64
				Host   string
				Status int
			}
		}
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			return 0, 0, err
		}
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			if err = json.NewDecoder(res.Body).Decode(&list); res.StatusCode != http.StatusOK {
				err = errors.New(res.Status)
			}
			res.Body.Close()
		}
		if err != nil && ctx.Err() == nil {
			return 0, 0, fmt.Errorf("ask the API at %s: %w", apiAddr, err)
		}
		for _, row := range list.Rows {
			if row.Host != shopAddr { // of an earlier example, or of something else
				continue
			}
			switch row.Status {
			case http.StatusCreated:
				good = row.ID
			case http.StatusBadRequest:
				bad = row.ID
			}
		}
		if good != 0 && bad != 0 {
			return good, bad, nil
		}
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return 0, 0, parent.Err()
			}
			return 0, 0, fmt.Errorf("the two orders did not show up at %s as expected. Is the proxy of another trafficmcp at the address of -listen, or a rule on?", apiAddr)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
