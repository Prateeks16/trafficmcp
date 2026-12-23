package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// client talks to the services.
type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient(api, token, proxy string) (*client, error) {
	base, err := url.Parse(strings.TrimRight(api, "/"))
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("DEPOT_API is not an address: %q", api)
	}
	if token == "" {
		return nil, errors.New("DEPOT_TOKEN is not set")
	}
	transport := &http.Transport{MaxIdleConnsPerHost: workers}
	if proxy != "" {
		address, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("HTTP_PROXY is not an address: %q", proxy)
		}
		transport.Proxy = http.ProxyURL(address)
	}
	// The supplier keeps the cart in a cookie.
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &client{base: base.String(), token: token, http: &http.Client{Transport: transport, Timeout: 15 * time.Second, Jar: jar}}, nil
}

// call sends one request with in as its JSON body, unless in is nil, and
// decodes the JSON answer into out, unless out is nil.
func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The services' cache can be a day old. Always ask for the current answer.
	req.Header.Set("Cache-Control", "no-cache")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("%s %s: %s", method, path, res.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

// workers is how many requests run at the same time.
const workers = 6

// each calls do for every item, a few at a time, and returns the results in
// the items' order.
func each[T, R any](items []T, do func(T) (R, error)) ([]R, error) {
	results := make([]R, len(items))
	errs := make([]error, len(items))
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, item := range items {
		slots <- struct{}{}
		wg.Go(func() {
			results[i], errs[i] = do(item)
			<-slots
		})
	}
	wg.Wait()
	return results, errors.Join(errs...)
}
