package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestNetworkFlag(t *testing.T) {
	a, _, client := startApp(t, settings{network: "offline", networkHosts: "a.test"})
	if res, err := client.Get("http://a.test/"); err == nil {
		res.Body.Close()
		t.Error("got an answer while offline")
	}
	if s, ok := a.sessions.Get(1); !ok || *s.Slowed != (store.Slowdown{Network: "Offline", Added: s.Slowed.Added}) {
		t.Errorf("stored %+v", s)
	}
	var out bytes.Buffer
	a.printAddresses(&out)
	if !strings.Contains(out.String(), "simulated for a.test: Offline") {
		t.Errorf("addresses: %s", &out)
	}
	out.Reset()
	printIgnored(&out, settings{network: "3g"})
	if !strings.Contains(out.String(), "-network has no effect") {
		t.Errorf("message = %q", &out)
	}
}

func TestNetworkFlagMistakes(t *testing.T) {
	for _, s := range []settings{{network: "5g"}, {network: "3g", networkHosts: "a.test:80"}, {networkHosts: "a.test"}} {
		if _, err := s.slowNetwork(); err == nil || !strings.HasPrefix(err.Error(), "-network") {
			t.Errorf("%+v: error = %v", s, err)
		}
	}
}
