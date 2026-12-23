package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// client talks to the shop's API.
type client struct {
	base string
	http *http.Client
}

func newClient(cfg config) (*client, error) {
	base, err := url.Parse(strings.TrimRight(cfg.API, "/"))
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("LEDGER_API is not an address: %q", cfg.API)
	}
	transport := &http.Transport{MaxIdleConnsPerHost: 32}
	if cfg.Proxy != "" {
		// Every request goes through the proxy, also to this machine, so a
		// local setup can be watched in a debugging proxy.
		proxy, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("HTTP_PROXY is not an address: %q", cfg.Proxy)
		}
		transport.Proxy = http.ProxyURL(proxy)
	}
	signed := &authTransport{next: transport, host: base.Host, token: cfg.Token}
	return &client{base: base.String(), http: &http.Client{Transport: signed, Timeout: 15 * time.Second}}, nil
}

// authTransport adds the shop API's token to requests.
type authTransport struct {
	next  http.RoundTripper
	host  string
	token string
}

func (t *authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Only the API itself gets the token. Downloads are sent on to a file
	// host whose links carry their own signature, and that host refuses a
	// request that also has an Authorization header.
	if r.URL.Host != t.host {
		return t.next.RoundTrip(r)
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return t.next.RoundTrip(r)
}

// request is one call to the API.
type request struct {
	method  string
	path    string
	body    []byte
	header  http.Header
	timeout time.Duration // for each try; 0 for the client's default
}

// response is the API's answer, with its body read.
type response struct {
	status int
	header http.Header
	body   []byte
}

const maxTries = 3

// do sends a request. The shop's API is often slow, so a request that times
// out or fails on the network is sent again, up to maxTries times in all.
func (c *client) do(ctx context.Context, req request) (response, error) {
	var last error
	for try := 1; try <= maxTries; try++ {
		res, err := c.once(ctx, req)
		if err == nil {
			return res, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return response{}, last
}

func (c *client) once(ctx context.Context, req request) (response, error) {
	if req.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.timeout)
		defer cancel()
	}
	var body io.Reader
	if req.body != nil {
		body = bytes.NewReader(req.body)
	}
	r, err := http.NewRequestWithContext(ctx, req.method, c.base+req.path, body)
	if err != nil {
		return response{}, err
	}
	for key, values := range req.header {
		r.Header[key] = values
	}
	if req.body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(r)
	if err != nil {
		return response{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, err
	}
	return response{status: res.StatusCode, header: res.Header, body: data}, nil
}

// getJSON fetches path and decodes the JSON answer into out.
func (c *client) getJSON(ctx context.Context, path string, out any) error {
	res, err := c.do(ctx, request{method: http.MethodGet, path: path})
	if err != nil {
		return err
	}
	if res.status != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, http.StatusText(res.status))
	}
	if err := json.Unmarshal(res.body, out); err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	return nil
}

// sleep waits for d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return errors.Join(errors.New("stopped while waiting"), ctx.Err())
	}
}
