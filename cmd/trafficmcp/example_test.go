package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// What a new user does: run the example, and let the agent compare the orders.
func TestExample(t *testing.T) {
	a, address, _ := startApp(t, settings{})
	apiAddr := strings.TrimPrefix(address, "http://")
	args := []string{"-listen", a.proxyListener.Addr().String(), "-api", apiAddr}
	for round := range 2 { // the second time, the orders of the first are there too
		var out bytes.Buffer
		if err := example(t.Context(), args, &out); err != nil {
			t.Fatal(err)
		}
		found := regexp.MustCompile(`took request #(\d+)\. It refused #(\d+)`).FindStringSubmatch(out.String())
		if found == nil || !strings.Contains(out.String(), address+"/") {
			t.Fatalf("output = %s", &out)
		}
		if want := []string{fmt.Sprint(round*4 + 2), fmt.Sprint(round*4 + 4)}; found[1] != want[0] || found[2] != want[1] {
			t.Errorf("round %d: orders %v, want %v", round, found[1:], want)
		}
		var id, other int
		fmt.Sscan(found[2], &id)
		fmt.Sscan(found[1], &other)
		result, err := connectAgent(t, address).CallTool(t.Context(), &sdk.CallToolParams{
			Name: "get_request", Arguments: map[string]any{"id": id, "compare_with": other},
		})
		if err != nil {
			t.Fatal(err)
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(text, `quantity: "2" -> 2`) || strings.Contains(text, "made-up-key") {
			t.Errorf("the agent gets:\n%s", text)
		}
	}
}

func TestExampleRunsItsOwn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out := &stopAt{text: "Ctrl-C", stop: cancel}
	if err := example(ctx, []string{"-listen", "127.0.0.1:0", "-api", "127.0.0.1:0"}, out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "refused #4") {
		t.Errorf("output = %s", out)
	}
}

// stopAt is an output that calls stop once the text is in it.
type stopAt struct {
	bytes.Buffer
	text string
	stop func()
}

func (s *stopAt) Write(data []byte) (int, error) {
	n, err := s.Buffer.Write(data)
	if strings.Contains(s.String(), s.text) {
		s.stop()
	}
	return n, err
}

// A proxy that is not there must end it at the first request, with a hint.
func TestExampleWrongProxy(t *testing.T) {
	_, address, _ := startApp(t, settings{})
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	var out bytes.Buffer
	err = example(t.Context(), []string{"-listen", closed.Addr().String(), "-api", strings.TrimPrefix(address, "http://")}, &out)
	if err == nil || strings.Count(err.Error(), "cannot send") != 1 || !strings.Contains(err.Error(), "-listen") || out.Len() > 0 {
		t.Errorf("%v, output %q", err, &out)
	}
}

func TestExamplePortTaken(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := other.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	defer other.Close()
	var out bytes.Buffer
	err = example(t.Context(), []string{"-listen", "127.0.0.1:0", "-api", other.Addr().String()}, &out)
	if err == nil || !strings.Contains(err.Error(), "no trafficmcp answers") || out.Len() > 0 {
		t.Errorf("%v, output %q", err, &out)
	}
}
