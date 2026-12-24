package mcp_test

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/api"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// This file tests the servers as a client sees them, over real connections. So
// it is outside of the package, and uses the real API server in front.

func startHTTP(t *testing.T, st *store.Store) *httptest.Server {
	t.Helper()
	server := mcp.NewServer(mcp.Options{Source: st, Redactor: redact.New(nil)})
	web := httptest.NewServer(api.NewServer(api.Options{Store: st, MCP: mcp.NewHTTPHandler(server)}).Handler)
	t.Cleanup(web.Close)
	return web
}

func connect(t *testing.T, transport sdk.Transport) *sdk.ClientSession {
	t.Helper()
	client := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil)
	session, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func callTool(t *testing.T, session *sdk.ClientSession, name string, arguments map[string]any) *sdk.CallToolResult {
	t.Helper()
	result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func text(result *sdk.CallToolResult) string {
	return result.Content[0].(*sdk.TextContent).Text
}

func oneSession() *store.Store {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "GET", URL: "http://a.example/one", Status: 200})
	return st
}

func TestHTTPClient(t *testing.T) {
	web := startHTTP(t, oneSession())
	session := connect(t, &sdk.StreamableClientTransport{Endpoint: web.URL + "/mcp"})
	if got := text(callTool(t, session, "list_requests", nil)); !strings.Contains(got, "1 200 GET a.example/one") {
		t.Errorf("list_requests = %q", got)
	}
}

func TestHTTPRejectsWebsites(t *testing.T) {
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	web := startHTTP(t, oneSession())
	tests := []struct {
		name, host, origin string
		want               int
	}{
		{"normal client", "", "", 200},
		{"local web page", "", "http://localhost:5173", 200},
		{"DNS rebinding", "evil.example", "", 403},
		{"website", "", "https://evil.example", 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", web.URL+"/mcp", strings.NewReader(initialize))
			req.RequestURI = "" // a client may not set it, but NewRequest does
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if tt.host != "" {
				req.Host = tt.host
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			res, err := web.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", res.StatusCode, tt.want)
			}
		})
	}
}

// A client talks to the forwarder, and the forwarder to a running server.
func TestForwarder(t *testing.T) {
	st := oneSession()
	web := startHTTP(t, st)
	forwarder, err := mcp.NewForwarder(t.Context(), web.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	clientSide, serverSide := sdk.NewInMemoryTransports()
	if _, err := forwarder.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session := connect(t, clientSide)
	direct := connect(t, &sdk.StreamableClientTransport{Endpoint: web.URL + "/mcp"})

	// The forwarder offers exactly what the running server offers.
	want, err := direct.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Tools, want.Tools) {
		t.Errorf("tools = %v, want %v", got.Tools, want.Tools)
	}
	if session.InitializeResult().Instructions != direct.InitializeResult().Instructions {
		t.Error("the instructions differ")
	}

	// It sees traffic that arrives later, and passes arguments and errors on.
	st.Add(store.Session{Method: "GET", URL: "http://a.example/two", Status: 200})
	result := callTool(t, session, "changes_since", map[string]any{"cursor": 1})
	if text(result) != "2 200 GET a.example/two 0B 0ms -\nnext 2\n" {
		t.Errorf("changes_since = %q", text(result))
	}
	result = callTool(t, session, "get_request", map[string]any{"id": 99})
	if !result.IsError || !strings.Contains(text(result), "there is no request 99") {
		t.Errorf("get_request = %q, error: %v", text(result), result.IsError)
	}

	// Without the proxy, the agent has to learn what happened.
	web.Close()
	result = callTool(t, session, "list_requests", nil)
	if !result.IsError || !strings.Contains(text(result), "not running any more") {
		t.Errorf("after the proxy ended: %q, error: %v", text(result), result.IsError)
	}
}

func TestForwarderRefusesOtherServers(t *testing.T) {
	other := sdk.NewServer(&sdk.Implementation{Name: "other"}, nil)
	web := httptest.NewServer(mcp.NewHTTPHandler(other))
	defer web.Close()
	if _, err := mcp.NewForwarder(t.Context(), web.URL); err == nil || !strings.Contains(err.Error(), "is not trafficmcp") {
		t.Errorf("error = %v", err)
	}
}
