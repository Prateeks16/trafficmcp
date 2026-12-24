package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/mcp"
)

func writeRules(t *testing.T, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

const mockRules = `{"rules": [{"name": "Down", "match": {"host": "api.invalid"}, "actions": {"mock": {"status": 503, "body": "closed"}}}]}`

func TestRulesFlag(t *testing.T) {
	a, _, client := startApp(t, settings{rules: writeRules(t, mockRules)})
	res, err := client.Get("http://api.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 503 || string(body) != "closed" {
		t.Errorf("got %d %q", res.StatusCode, body)
	}
	var out bytes.Buffer
	a.printAddresses(&out)
	if !strings.Contains(out.String(), "Rules:          1 on") || strings.Contains(out.String(), "Agents:") {
		t.Errorf("addresses: %s", &out)
	}
}

func TestRulesFlagMistakes(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "it-ran")
	t.Setenv(recordedVariable, "1")
	bad := writeRules(t, `{"rules": [{"name": "Typo", "match": {"hots": "a"}, "actions": {"block": true}}]}`)
	_, err := newCapture(settings{listen: "127.0.0.1:0", rules: bad})
	if err == nil || !strings.HasPrefix(err.Error(), "-rules: ") || !strings.Contains(err.Error(), `rule 1 ("Typo"): hots:`) {
		t.Errorf("error = %v", err)
	}
	if code := record(t.Context(), []string{"-rules", bad, "-har", filepath.Join(t.TempDir(), "out.har"), "--", os.Args[0], "arguments", marker}); code != exitOurs {
		t.Errorf("exit code %d", code)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command ran although there is a mistake in its rules")
	}
}

func TestRecordWithRules(t *testing.T) {
	_, _, sessions := runRecord(t, []string{"-rules", writeRules(t, mockRules)}, "get", "http://api.invalid/")
	if len(sessions) != 1 || sessions[0].Status != 503 || sessions[0].Answer != "mock" || sessions[0].Rules[0].Name != "Down" {
		t.Errorf("the HAR has %+v", sessions)
	}
}

// The switch works over HTTP, and also for an agent that joins with "mcp".
func TestAllowChangesFlag(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	for _, allowed := range []bool{false, true} {
		a, address, client := startApp(t, settings{allowChanges: allowed})
		if res, err := client.Get(server.URL); err != nil {
			t.Fatal(err)
		} else {
			res.Body.Close()
		}
		var out bytes.Buffer
		a.printAddresses(&out)
		if strings.Contains(out.String(), "Agents:") != allowed {
			t.Errorf("addresses: %s", &out)
		}

		session := connectAgent(t, address)
		result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "replay", Arguments: map[string]any{"id": 1}})
		if works := err == nil && !result.IsError; works != allowed {
			t.Errorf("allowed = %v: %+v, %v", allowed, result, err)
		}
	}
}

// connectAgent joins like an agent that runs "trafficmcp mcp".
func connectAgent(t *testing.T, address string) *sdk.ClientSession {
	t.Helper()
	forwarder, err := mcp.NewForwarder(t.Context(), address+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	clientSide, serverSide := sdk.NewInMemoryTransports()
	if _, err := forwarder.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestIgnoredRuleFlags(t *testing.T) {
	var out bytes.Buffer
	printIgnored(&out, settings{rules: "rules.json", allowChanges: true, prices: "prices.json"})
	if !strings.Contains(out.String(), "-prices has no effect") || !strings.Contains(out.String(), "-rules has no effect") || !strings.Contains(out.String(), "-allow-changes has no effect") {
		t.Errorf("messages = %q", &out)
	}
}
