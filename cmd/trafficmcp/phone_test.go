package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/android"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/osint"
)

const emulator = "emulator-5554"

type phoneADB struct {
	t        *testing.T
	proxy    string
	reverse  string
	snapshot string
	cert     bool
}

func (f *phoneADB) Run(ctx context.Context, serial string, args ...string) (string, string, error) {
	f.t.Helper()
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	call := strings.Join(args, " ")
	switch {
	case serial == "" && call == "devices -l":
		return "List of devices attached\n" + emulator + " device\n", "", nil
	case serial != emulator:
		f.t.Fatalf("unexpected device %q for %q", serial, call)
	case call == "reverse --list":
		if f.reverse != "" {
			return "UsbFfs " + f.reverse + " " + f.reverse + "\n", "", nil
		}
	case strings.HasPrefix(call, "reverse --no-rebind tcp:"):
		if _, err := os.Stat(f.snapshot); err != nil {
			f.t.Fatalf("reverse was created before saving the state: %v", err)
		}
		f.reverse = args[2]
	case call == "reverse --remove "+f.reverse:
		f.reverse = ""
	case call == "shell settings get global http_proxy":
		return f.proxy + "\n", "", nil
	case strings.HasPrefix(call, "shell settings get global global_"):
		return "null\n", "", nil
	case strings.HasPrefix(call, "shell settings put global http_proxy "):
		f.proxy = strings.Trim(args[5], "'")
	case call == "shell settings delete global http_proxy":
		f.proxy = "null"
	case strings.HasPrefix(call, "shell if [ -e "):
		return "absent\n", "", nil
	case args[0] == "push" && args[2] == android.RemoteCertificate:
		pem, err := os.ReadFile(args[1])
		if err != nil || !bytes.HasPrefix(pem, []byte("-----BEGIN CERTIFICATE-----")) {
			f.t.Fatalf("push did not get the public PEM certificate: %v", err)
		}
		f.cert = true
	case call == "shell rm -f "+android.RemoteCertificate:
		f.cert = false
	case call == "shell getprop ro.build.version.sdk":
		return "34\n", "", nil
	case call == "shell am start -a android.settings.SECURITY_SETTINGS":
		return "Starting: Intent { act=android.settings.SECURITY_SETTINGS }\n", "", nil
	default:
		f.t.Fatalf("unexpected adb command %q", call)
	}
	return "", "", nil
}

func TestPhoneRun(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%t", keep), func(t *testing.T) {
			scratch := t.TempDir()
			t.Setenv("APPDATA", scratch)
			t.Setenv("XDG_CONFIG_HOME", scratch)
			t.Setenv("HOME", scratch) // the macOS config directory is relative to HOME
			dir, err := ca.DefaultDir()
			if err != nil {
				t.Fatal(err)
			}
			fake := &phoneADB{t: t, proxy: "null", snapshot: android.StateFile(dir, emulator)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			watchClosed := false
			watch := func(path, serial string) (io.Closer, error) {
				if path != fake.snapshot || serial != emulator {
					t.Fatalf("watchdog got %q and %q", path, serial)
				}
				return closeFunc(func() error {
					watchClosed = true
					// The watchdog can take the lock after the parent is done. A
					// normal exit has already dealt with this owner's snapshot.
					message, err := osint.WatchRestore(strings.NewReader(""), func() (string, error) {
						return restorePhoneAfterExit(fake, dir, emulator, os.Getpid())
					})
					if err != nil || message != "" {
						t.Errorf("watchdog after normal exit: %q, %v", message, err)
					}
					return nil
				}), nil
			}
			var out bytes.Buffer
			serve := func(a *app, ctx context.Context) error {
				if !fake.cert || fake.proxy != a.proxyListener.Addr().String() || fake.reverse == "" {
					t.Fatalf("device setup: %+v", fake)
				}
				done := make(chan error, 1)
				go func() { done <- a.serve(ctx) }()
				testPhoneCapture(t, a)
				cancel()
				return <-done
			}
			s := settings{listen: "127.0.0.1:0", api: "127.0.0.1:0"}
			if err := servePhone(ctx, s, phoneOptions{keep: keep}, fake, &out, watch, serve); err != nil {
				t.Fatal(err)
			}
			if !watchClosed {
				t.Error("watchdog was not released")
			}
			if keep {
				if !fake.cert || fake.proxy == "null" || fake.reverse == "" {
					t.Fatal("-keep did not preserve the device setup")
				}
				device, err := android.Open(fake, dir, emulator)
				if err != nil {
					t.Fatal(err)
				}
				defer device.Close()
				if err := restorePhone(t.Context(), device, 0, &out); err != nil {
					t.Fatal(err)
				}
			}
			if fake.cert || fake.proxy != "null" || fake.reverse != "" {
				t.Fatalf("device setup after restore: %+v", fake)
			}
			if _, err := os.Stat(fake.snapshot); !os.IsNotExist(err) {
				t.Errorf("snapshot still exists: %v", err)
			}
			t.Logf("\n%s", &out)
		})
	}
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

func testPhoneCapture(t *testing.T, a *app) {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "trafficmcp phone")
	}))
	defer target.Close()
	proxy, err := url.Parse("http://" + a.proxyListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	res, err := client.Get(target.URL + "/phone-probe")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var feed bytes.Buffer
	if err := printChanges(&feed, a.apiListener.Addr().String(), 0); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(feed.String(), "/phone-probe") {
		t.Fatalf("proxy status = %d, API changes = %q", res.StatusCode, &feed)
	}
}
