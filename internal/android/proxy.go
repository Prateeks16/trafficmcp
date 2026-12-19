package android

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	httpProxy  = "http_proxy"
	proxyHost  = "global_http_proxy_host"
	proxyPort  = "global_http_proxy_port"
	missing    = "null" // what settings get prints for a missing key
	clearProxy = ":0"
)

// Android can update the split settings when http_proxy changes, so save them
// together, including the exclusion list and PAC URL.
var proxyKeys = []string{httpProxy, proxyHost, proxyPort, "global_http_proxy_exclusion_list", "global_proxy_pac_url"}

// Device holds the per-device lock until Close. The settings, port and
// certificate file must be changed by only one trafficmcp at a time.
type Device struct {
	adb    ADB
	serial string
	file   string
	lock   *os.File
}

// Open locks the device's state file. The lock file stays in the config folder
// so processes always lock the same file. The OS releases the lock on exit.
func Open(adb ADB, dir, serial string) (*Device, error) {
	file := StateFile(dir, serial)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(lock); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock Android device %s (is another trafficmcp using it?): %w", serial, err)
	}
	return &Device{adb: adb, serial: serial, file: file, lock: lock}, nil
}

func (d *Device) Close() error { return d.lock.Close() }

// On saves the old settings, adds the reverse and points the phone at the
// proxy. The caller must arrange to call Restore even if On fails.
func (d *Device) On(ctx context.Context, owner, port int, certPath string) error {
	old, err := load(d.file)
	if err != nil {
		return err
	}
	if old != nil {
		return fmt.Errorf("restore the last Android proxy session for %s before starting another", d.serial)
	}
	s := state{Serial: d.serial, Owner: owner, Port: port, Saved: make(map[string]string)}
	for _, key := range proxyKeys {
		value, err := d.setting(ctx, "get", key)
		if err != nil {
			return err
		}
		s.Saved[key] = value
	}
	if err := d.checkFilesAndPort(ctx, s); err != nil {
		return err
	}
	if err := d.save(s); err != nil {
		return fmt.Errorf("save Android proxy settings: %w", err)
	}
	if _, err := d.run(ctx, "reverse", "--no-rebind", s.endpoint(), s.endpoint()); err != nil {
		return err
	}
	if _, err := d.setting(ctx, "put", httpProxy, s.address()); err != nil {
		return err
	}
	value, err := d.setting(ctx, "get", httpProxy)
	if err != nil {
		return err
	}
	if value != s.address() {
		return fmt.Errorf("Android did not accept the proxy change: %s is %q", httpProxy, value)
	}
	_, err = d.run(ctx, "push", certPath, RemoteCertificate)
	return err
}

func (d *Device) checkFilesAndPort(ctx context.Context, s state) error {
	destination, err := d.reverseTo(ctx, s.endpoint())
	if err != nil {
		return err
	}
	if destination != "" {
		return fmt.Errorf("Android port %d already has an adb reverse rule. Choose another port with -listen", s.Port)
	}
	out, err := d.run(ctx, "shell", "if [ -e "+RemoteCertificate+" ]; then echo present; else echo absent; fi")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "absent" {
		return fmt.Errorf("move or remove the existing %s on Android before starting trafficmcp", RemoteCertificate)
	}
	return nil
}

// Keep leaves the settings in place on a normal exit. A crash before this
// point still lets the watchdog restore them for this owner.
func (d *Device) Keep(owner int) error {
	s, err := load(d.file)
	if err != nil || s == nil || s.Owner != owner {
		return err
	}
	s.Owner = 0 // only a later phone command can restore this snapshot
	return d.save(*s)
}

// Restore puts back the saved proxy settings and removes the reverse and the
// downloaded certificate file. Pass owner 0 to restore any saved session.
func (d *Device) Restore(ctx context.Context, owner int) (string, error) {
	s, err := load(d.file)
	if err != nil || s == nil || (owner != 0 && s.Owner != owner) {
		return "", err
	}
	message, err := d.restore(ctx, s)
	if err != nil {
		return "", fmt.Errorf("could not finish restoring Android device %s: %w\nSettings were saved and will be restored the next time you run trafficmcp phone or phone off for this device while it is connected", d.serial, err)
	}
	if err := os.Remove(d.file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return message, nil
}

func (d *Device) restore(ctx context.Context, s *state) (string, error) {
	current, err := d.setting(ctx, "get", httpProxy)
	if err != nil {
		return "", err
	}
	message := fmt.Sprintf("The Android proxy settings on %s were changed after setup and were left as they are.", d.serial)
	prior := s.Saved[httpProxy]
	if current == s.address() || (s.Restoring && (current == prior || current == s.restoreAddress())) {
		if err := d.restoreSettings(ctx, s, current); err != nil {
			return "", err
		}
		message = fmt.Sprintf("Restored the Android proxy settings on %s.", d.serial)
	} else if current == prior {
		message = fmt.Sprintf("The Android proxy settings on %s are already back to what they were.", d.serial)
	}
	if err := d.removeReverse(ctx, s.endpoint()); err != nil {
		return "", err
	}
	if _, err := d.run(ctx, "shell", "rm", "-f", RemoteCertificate); err != nil {
		return "", err
	}
	return message + " Removed the trafficmcp connection and download.", nil
}

func (d *Device) restoreSettings(ctx context.Context, s *state, current string) error {
	if !s.Restoring {
		// Remember that the intermediate :0 or the saved value can be ours
		// when retrying after a partial restore.
		s.Restoring = true
		if err := d.save(*s); err != nil {
			return err
		}
	}
	prior := s.Saved[httpProxy]
	target := s.restoreAddress()
	if current == s.address() {
		if _, err := d.setting(ctx, "put", httpProxy, target); err != nil {
			return err
		}
		current = target
	}
	if current == target {
		if err := d.waitForProxyUpdate(ctx, s, target); err != nil {
			return err
		}
	}
	for _, key := range proxyKeys[1:] {
		value, err := d.setting(ctx, "get", key)
		if err != nil {
			return err
		}
		if value != s.Saved[key] {
			if err := d.writeSetting(ctx, key, s.Saved[key]); err != nil {
				return err
			}
		}
	}
	if (prior == missing || prior == "") && current != prior {
		return d.writeSetting(ctx, httpProxy, prior)
	}
	return nil
}

// The connectivity service watches http_proxy. Publish a previous direct
// proxy there temporarily if it was configured in the split settings only.
func (s state) restoreAddress() string {
	if prior := s.Saved[httpProxy]; prior != missing && prior != "" {
		return prior
	}
	host := s.Saved[proxyHost]
	port, _ := strconv.Atoi(s.Saved[proxyPort])
	pac := s.Saved["global_proxy_pac_url"]
	if (pac == missing || pac == "") && host != missing && host != "" && !strings.Contains(host, ":") && port > 0 && port <= 65535 {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return clearProxy
}

// Android's proxy service reads http_proxy asynchronously and can change the
// split settings. Give it a chance to process the new address before undoing
// those side effects or deleting the :0 that tells it to clear the proxy.
func (d *Device) waitForProxyUpdate(ctx context.Context, s *state, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if target == s.address() {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	timeout := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if wait.Err() == context.DeadlineExceeded && errors.Is(err, context.DeadlineExceeded) {
			return nil
		}
		return err
	}
	for {
		host, err := d.setting(wait, "get", proxyHost)
		if err != nil || host != "127.0.0.1" {
			return timeout(err)
		}
		port, err := d.setting(wait, "get", proxyPort)
		if err != nil || port != strconv.Itoa(s.Port) {
			return timeout(err)
		}
		select {
		case <-wait.Done():
			return timeout(wait.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (d *Device) reverseTo(ctx context.Context, endpoint string) (string, error) {
	output, err := d.run(ctx, "reverse", "--list")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[len(fields)-2] == endpoint {
			return fields[len(fields)-1], nil
		}
	}
	return "", nil
}

func (d *Device) removeReverse(ctx context.Context, endpoint string) error {
	destination, err := d.reverseTo(ctx, endpoint)
	if err != nil || destination != endpoint {
		return err
	}
	_, err = d.run(ctx, "reverse", "--remove", endpoint)
	return err
}

func (d *Device) writeSetting(ctx context.Context, key, value string) error {
	if value == missing {
		_, err := d.setting(ctx, "delete", key)
		return err
	}
	_, err := d.setting(ctx, "put", key, value)
	return err
}

func (d *Device) setting(ctx context.Context, action, key string, value ...string) (string, error) {
	args := []string{"shell", "settings", action, "global", key}
	if len(value) != 0 {
		// adb joins shell arguments into a command for the device's shell.
		args = append(args, "'"+strings.ReplaceAll(value[0], "'", `'"'"'`)+"'")
	}
	output, err := d.run(ctx, args...)
	return strings.TrimSuffix(strings.TrimSuffix(output, "\n"), "\r"), err
}

func (d *Device) run(ctx context.Context, args ...string) (string, error) {
	return run(ctx, d.adb, d.serial, args...)
}
