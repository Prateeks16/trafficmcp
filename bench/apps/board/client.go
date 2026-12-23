package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// client talks to the team's API.
type client struct {
	base  string
	http  *http.Client
	token string
}

func newClient(base string) *client {
	transport := &http.Transport{Proxy: proxyFromEnv, MaxIdleConnsPerHost: 64}
	return &client{base: base, http: &http.Client{Transport: transport, Timeout: 10 * time.Second}}
}

// proxyFromEnv uses HTTP_PROXY for every request. Unlike
// http.ProxyFromEnvironment it also proxies 127.0.0.1, so a local setup can be
// watched in a debugging proxy.
func proxyFromEnv(*http.Request) (*url.URL, error) {
	if value := os.Getenv("HTTP_PROXY"); value != "" {
		return url.Parse(value)
	}
	return nil, nil
}

// Login signs in and keeps the token for later calls.
func (c *client) Login(ctx context.Context, user string) error {
	body, _ := json.Marshal(map[string]string{"user": user})
	var reply struct {
		Token string `json:"token"`
	}
	if err := c.call(ctx, http.MethodPost, "/login", body, &reply); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	c.token = reply.Token
	return nil
}

// Me returns who the token belongs to.
func (c *client) Me(ctx context.Context) (string, error) {
	var reply struct {
		User string `json:"user"`
	}
	if err := c.call(ctx, http.MethodGet, "/me", nil, &reply); err != nil {
		return "", fmt.Errorf("me: %w", err)
	}
	return reply.User, nil
}

// Widget refreshes one widget.
func (c *client) Widget(ctx context.Context, path string) error {
	return c.call(ctx, http.MethodGet, path, nil, nil)
}

func (c *client) call(ctx context.Context, method, path string, body []byte, reply any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", resp.Status)
	}
	if reply == nil {
		return nil
	}
	return json.Unmarshal(data, reply)
}
