package android

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

const (
	testSerial = "emulator-5554"
	owner      = 123
	port       = 8888
	address    = "127.0.0.1:8888"
	certPath   = "trafficmcp-ca.pem"
)

func settingsRead(http, host, port, exclusions, pac string) []command {
	return []command{
		{"shell settings get global http_proxy", http + "\r\n", ""},
		{"shell settings get global global_http_proxy_host", host + "\n", ""},
		{"shell settings get global global_http_proxy_port", port + "\n", ""},
		{"shell settings get global global_http_proxy_exclusion_list", exclusions + "\n", ""},
		{"shell settings get global global_proxy_pac_url", pac + "\n", ""},
	}
}

func onCommands(http, host, port, exclusions, pac string) []command {
	return append(settingsRead(http, host, port, exclusions, pac),
		command{args: "reverse --list"},
		command{"shell if [ -e " + RemoteCertificate + " ]; then echo present; else echo absent; fi", "absent\n", ""},
		command{args: "reverse --no-rebind tcp:8888 tcp:8888"},
		command{args: "shell settings put global http_proxy '127.0.0.1:8888'"},
		command{"shell settings get global http_proxy", address + "\n", ""},
		command{args: "push trafficmcp-ca.pem " + RemoteCertificate},
	)
}

func cleanupCommands() []command {
	return []command{
		{"reverse --list", "UsbFfs tcp:8888 tcp:8888\nUsbFfs tcp:8889 tcp:8080\n", ""},
		{args: "reverse --remove tcp:8888"},
		{args: "shell rm -f " + RemoteCertificate},
	}
}

func TestPhoneRoundTrip(t *testing.T) {
	for _, tt := range []struct {
		name, http, host, port, exclude, pac string
		restore                              []command
	}{
		{
			name: "no proxy before", http: missing, host: missing, port: missing, exclude: missing, pac: missing,
			restore: []command{
				{args: "shell settings put global http_proxy ':0'"},
				{"shell settings get global global_http_proxy_host", "\n", ""},
				{"shell settings get global global_http_proxy_host", "\n", ""},
				{args: "shell settings delete global global_http_proxy_host"},
				{"shell settings get global global_http_proxy_port", "0\n", ""},
				{args: "shell settings delete global global_http_proxy_port"},
				{"shell settings get global global_http_proxy_exclusion_list", "\n", ""},
				{args: "shell settings delete global global_http_proxy_exclusion_list"},
				{"shell settings get global global_proxy_pac_url", "\n", ""},
				{args: "shell settings delete global global_proxy_pac_url"},
				{args: "shell settings delete global http_proxy"},
			},
		},
		{
			name: "proxy before", http: "proxy.example:3128", host: "proxy.example", port: "3128", exclude: "some'list", pac: missing,
			restore: []command{
				{args: "shell settings put global http_proxy 'proxy.example:3128'"},
				{"shell settings get global global_http_proxy_host", "proxy.example\n", ""},
				{"shell settings get global global_http_proxy_host", "proxy.example\n", ""},
				{"shell settings get global global_http_proxy_port", "3128\n", ""},
				{"shell settings get global global_http_proxy_exclusion_list", "\n", ""},
				{args: `shell settings put global global_http_proxy_exclusion_list 'some'"'"'list'`},
				{"shell settings get global global_proxy_pac_url", "null\n", ""},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			file := StateFile(dir, testSerial)
			adb := script{t: t, serial: testSerial, steps: onCommands(tt.http, tt.host, tt.port, tt.exclude, tt.pac)}
			adb.check = func(call string) {
				if strings.HasPrefix(call, "reverse --no-rebind") {
					old, err := load(file)
					want := map[string]string{httpProxy: tt.http, proxyHost: tt.host, proxyPort: tt.port, proxyKeys[3]: tt.exclude, proxyKeys[4]: tt.pac}
					if err != nil || old == nil || old.Owner != owner || !reflect.DeepEqual(old.Saved, want) {
						t.Fatalf("reverse ran before a complete snapshot: %v, %v", old, err)
					}
				}
			}
			d := openTestDevice(t, &adb, dir)
			if err := d.On(t.Context(), owner, port, certPath); err != nil {
				t.Fatal(err)
			}
			adb.done()
			if pending, err := Pending(dir); err != nil || !reflect.DeepEqual(pending, []string{testSerial}) {
				t.Fatalf("pending = %v, %v", pending, err)
			}
			adb.steps = append([]command{{"shell settings get global http_proxy", address + "\n", ""}}, tt.restore...)
			adb.steps = append(adb.steps, cleanupCommands()...)
			if message, err := d.Restore(t.Context(), owner); err != nil || !strings.HasPrefix(message, "Restored") {
				t.Fatalf("restore: %q, %v", message, err)
			} else {
				t.Log(message)
			}
			adb.done()
			if message, err := d.Restore(t.Context(), owner); err != nil || message != "" {
				t.Fatalf("second restore: %q, %v", message, err)
			}
		})
	}
}

func TestRestoreLeftover(t *testing.T) {
	for _, tt := range []struct {
		name, current, want string
		steps               []command
	}{
		{"crash", address, "Restored", []command{
			{args: "shell settings put global http_proxy 'previous:80'"},
			{"shell settings get global global_http_proxy_host", "previous\n", ""},
			{"shell settings get global global_http_proxy_host", "null\n", ""},
			{"shell settings get global global_http_proxy_port", "null\n", ""},
			{"shell settings get global global_http_proxy_exclusion_list", "null\n", ""},
			{"shell settings get global global_proxy_pac_url", "null\n", ""},
		}},
		{"changed by user", "different:81", "left as they are", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			adb := script{t: t, serial: testSerial, steps: onCommands("previous:80", missing, missing, missing, missing)}
			d := openTestDevice(t, &adb, dir)
			if err := d.On(t.Context(), owner, port, certPath); err != nil {
				t.Fatal(err)
			}
			adb.done()
			d.Close() // parent is gone, but its snapshot is left behind
			d = openTestDevice(t, &adb, dir)
			if msg, err := d.Restore(t.Context(), owner+1); err != nil || msg != "" {
				t.Fatalf("obsolete watchdog: %q, %v", msg, err)
			}
			adb.steps = append([]command{{"shell settings get global http_proxy", tt.current + "\n", ""}}, tt.steps...)
			adb.steps = append(adb.steps, cleanupCommands()...)
			if message, err := d.Restore(t.Context(), 0); err != nil || !strings.Contains(message, tt.want) {
				t.Fatalf("restore leftover: %q, %v", message, err)
			}
			adb.done()
		})
	}
}

func TestRestoreDisconnected(t *testing.T) {
	dir := t.TempDir()
	adb := script{t: t, serial: testSerial, steps: onCommands(missing, missing, missing, missing, missing)}
	d := openTestDevice(t, &adb, dir)
	if err := d.On(t.Context(), owner, port, certPath); err != nil {
		t.Fatal(err)
	}
	adb.steps = []command{{args: "shell settings get global http_proxy", stderr: "adb: device not found"}}
	if _, err := d.Restore(t.Context(), owner); err == nil || !strings.Contains(err.Error(), "while it is connected") {
		t.Fatalf("restore disconnected: %v", err)
	}
	adb.done()
	if _, err := os.Stat(StateFile(dir, testSerial)); err != nil {
		t.Fatal("snapshot was lost:", err)
	}
}

func TestRetryAfterInterruptedRestore(t *testing.T) {
	dir := t.TempDir()
	adb := script{t: t, serial: testSerial, steps: onCommands(missing, missing, missing, missing, missing)}
	d := openTestDevice(t, &adb, dir)
	if err := d.On(t.Context(), owner, port, certPath); err != nil {
		t.Fatal(err)
	}
	adb.steps = []command{
		{"shell settings get global http_proxy", address + "\n", ""},
		{args: "shell settings put global http_proxy ':0'"},
		{args: "shell settings get global global_http_proxy_host", stderr: "adb: device disconnected"},
	}
	if _, err := d.Restore(t.Context(), owner); err == nil {
		t.Fatal("restore succeeded despite losing the device")
	}
	adb.done()
	adb.steps = append([]command{
		{"shell settings get global http_proxy", ":0\n", ""},
		{"shell settings get global global_http_proxy_host", "null\n", ""},
		{"shell settings get global global_http_proxy_host", "null\n", ""},
		{"shell settings get global global_http_proxy_port", "null\n", ""},
		{"shell settings get global global_http_proxy_exclusion_list", "null\n", ""},
		{"shell settings get global global_proxy_pac_url", "null\n", ""},
		{args: "shell settings delete global http_proxy"},
	}, cleanupCommands()...)
	if msg, err := d.Restore(t.Context(), 0); err != nil || !strings.HasPrefix(msg, "Restored") {
		t.Fatalf("retry = %q, %v", msg, err)
	}
	adb.done()
}

func TestRefuseExistingReverse(t *testing.T) {
	dir := t.TempDir()
	adb := script{t: t, serial: testSerial, steps: append(settingsRead(missing, missing, missing, missing, missing),
		command{"reverse --list", "UsbFfs tcp:8888 tcp:8888\n", ""})}
	d := openTestDevice(t, &adb, dir)
	if err := d.On(t.Context(), owner, port, certPath); err == nil || !strings.Contains(err.Error(), "already has an adb reverse rule") {
		t.Fatalf("setup with existing reverse: %v", err)
	}
	if msg, err := d.Restore(t.Context(), owner); err != nil || msg != "" {
		t.Fatalf("restore after refusal: %q, %v", msg, err)
	}
	adb.done()
}

func TestLockReleasedOnClose(t *testing.T) {
	dir := t.TempDir()
	adb := &script{t: t, serial: testSerial}
	d := openTestDevice(t, adb, dir)
	if other, err := Open(adb, dir, testSerial); err == nil {
		other.Close()
		t.Fatal("second session took the lock")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	other := openTestDevice(t, adb, dir)
	if _, err := other.Restore(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
}

func openTestDevice(t *testing.T, adb ADB, dir string) *Device {
	t.Helper()
	d, err := Open(adb, dir, testSerial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
