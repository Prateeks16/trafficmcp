package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A price from the file of the user must get to the web UI and to agents.
func TestPricesFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, []byte(`{"models": {"my-model": {"input": 1, "output": 2}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"my-model","choices":[],"usage":{"prompt_tokens":1000000,"completion_tokens":1000000}}`)
	}))
	defer server.Close()

	_, address, client := startApp(t, settings{prices: path})
	res, err := client.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"my-model","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()

	res, err = http.Get(address + "/api/calls?ids=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var calls []struct {
		Model   string
		CostUSD float64 `json:"cost_usd"`
		Own     bool    `json:"own_price"`
	}
	if err := json.NewDecoder(res.Body).Decode(&calls); err != nil || len(calls) != 1 || calls[0].Model != "my-model" || calls[0].CostUSD != 3 || !calls[0].Own {
		t.Errorf("calls = %+v, %v; want my-model for 3 dollars, by its own price", calls, err)
	}

	result, err := connectAgent(t, address).CallTool(t.Context(), &sdk.CallToolParams{Name: "get_request", Arguments: map[string]any{"id": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if text := result.Content[0].(*sdk.TextContent).Text; !strings.Contains(text, "About $3.0000 at a price that the user has set.") {
		t.Errorf("an agent sees %s", text)
	}
}

func TestPricesFlagMistakes(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newApp(settings{listen: "127.0.0.1:0", prices: "missing.json"}, listener); err == nil || !strings.HasPrefix(err.Error(), "-prices: ") {
		t.Errorf("error = %v", err)
	}
	if _, err := listener.Accept(); err == nil {
		t.Error("the port of the API is still open")
	}
}
