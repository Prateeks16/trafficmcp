package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/android"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/osint"
)

type phoneOptions struct {
	serial string
	adb    string
	keep   bool
}

func (p *phoneOptions) register(flags *flag.FlagSet) {
	flags.StringVar(&p.serial, "serial", "", "Android device `serial` from adb devices -l")
	flags.StringVar(&p.adb, "adb", "", "`path` to adb, if it is outside the SDK and PATH")
}

func phoneCommand(ctx context.Context, args []string) error {
	var phone phoneOptions
	if len(args) > 0 && args[0] == "off" {
		flags := flag.NewFlagSet("phone off", flag.ExitOnError)
		phone.register(flags)
		parse(flags, args[1:])
		return phoneOff(ctx, phone, os.Stdout)
	}
	s := settings{api: defaultAPI}
	flags := flag.NewFlagSet("phone", flag.ExitOnError)
	phone.register(flags)
	s.registerCapture(flags)
	s.registerPrices(flags)
	flags.StringVar(&s.listen, "listen", defaultListen, "`address` of the proxy on 127.0.0.1")
	flags.BoolVar(&phone.keep, "keep", false, "keep the Android proxy and reverse rule when exiting normally")
	parse(flags, args)
	return runPhone(ctx, s, phone, os.Stdout, (*app).serve)
}

func mcpWithPhone(ctx context.Context, s settings, phone phoneOptions) error {
	return runPhone(ctx, s, phone, os.Stderr, func(a *app, ctx context.Context) error {
		restoreLeftover(os.Stderr)
		turnOff, err := a.useSystemProxy(s.systemProxy, os.Stderr)
		if err != nil {
			return fmt.Errorf("-system-proxy: %w", err)
		}
		defer turnOff()
		return a.serveStdio(ctx)
	})
}

func runPhone(ctx context.Context, s settings, phone phoneOptions, out io.Writer, serve func(*app, context.Context) error) error {
	adb, err := android.FindADB(phone.adb)
	if err != nil {
		return err
	}
	return servePhone(ctx, s, phone, adb, out, func(file, serial string) (io.Closer, error) {
		return osint.StartPhoneWatchdog(file, string(adb), serial)
	}, serve)
}

func servePhone(ctx context.Context, s settings, phone phoneOptions, adb android.ADB, out io.Writer,
	watch func(file, serial string) (io.Closer, error), serve func(*app, context.Context) error) (err error) {
	// adb reverse connects to localhost on the host. Use IPv4 loopback so
	// the same address also works on hosts where localhost prefers IPv6.
	host, port, err := net.SplitHostPort(s.listen)
	if err != nil || (host != "127.0.0.1" && !strings.EqualFold(host, "localhost")) {
		return errors.New("-listen for phone must use 127.0.0.1 or localhost and a port")
	}
	s.listen = net.JoinHostPort("127.0.0.1", port)
	serial, err := android.SelectDevice(ctx, adb, phone.serial)
	if err != nil {
		return err
	}
	dir, err := ca.DefaultDir()
	if err != nil {
		return err
	}
	device, err := android.Open(adb, dir, serial)
	if err != nil {
		return err
	}
	var watcher io.Closer
	defer func() {
		device.Close() // the watchdog must be able to take the lock after us
		if watcher != nil {
			watcher.Close()
		}
	}()
	if err := restorePhone(ctx, device, 0, out); err != nil {
		return err
	}
	apiListener, err := loopback.Listen(s.api)
	if err != nil {
		return fmt.Errorf("-api: %w", err)
	}
	a, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	defer a.closeListeners()
	watcher, err = watch(android.StateFile(dir, serial), serial)
	if err != nil {
		return fmt.Errorf("start the Android proxy watchdog: %w", err)
	}
	owner := os.Getpid()
	var configured bool
	defer func() {
		if configured && phone.keep && (err == nil || errors.Is(err, context.Canceled)) {
			keepErr := device.Keep(owner)
			if keepErr == nil {
				fmt.Fprintf(out, "Android proxy left on. To undo it, run trafficmcp phone off -serial %s.\n", serial)
				return
			}
			err = errors.Join(err, keepErr)
		}
		// The context that ended the proxy is already cancelled.
		if restoreErr := restorePhone(context.Background(), device, owner, out); restoreErr != nil {
			fmt.Fprintf(out, "Warning: %v\n", restoreErr)
			err = errors.Join(err, restoreErr)
		}
	}()
	portNumber := a.proxyListener.Addr().(*net.TCPAddr).Port
	if err := device.On(ctx, owner, portNumber, a.ca.CertPath()); err != nil {
		return err
	}
	fmt.Fprintf(out, "Android device %s uses proxy 127.0.0.1:%d through adb reverse.\n", serial, portNumber)
	if android.IsEmulator(ctx, adb, serial) {
		fmt.Fprintln(out, "Android emulator detected. Chrome and WebView use its global proxy.")
	}
	device.ShowInstall(ctx, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	configured = true
	a.printAddresses(out)
	return serve(a, ctx)
}

func phoneOff(ctx context.Context, phone phoneOptions, out io.Writer) error {
	dir, err := ca.DefaultDir()
	if err != nil {
		return err
	}
	serial := phone.serial
	if serial == "" {
		pending, err := android.Pending(dir)
		if err != nil {
			return err
		}
		switch len(pending) {
		case 0:
		case 1:
			serial = pending[0]
		default:
			slices.Sort(pending)
			return fmt.Errorf("several Android devices have saved settings: %s. Choose one with -serial", strings.Join(pending, ", "))
		}
	}
	_, err = os.Stat(android.StateFile(dir, serial))
	if serial == "" || errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(out, "There are no saved Android proxy settings to restore.")
		return nil
	}
	if err != nil {
		return err
	}
	adb, err := android.FindADB(phone.adb)
	if err != nil {
		return err
	}
	device, err := android.Open(adb, dir, serial)
	if err != nil {
		return err
	}
	defer device.Close()
	return restorePhone(ctx, device, 0, out)
}

func restorePhone(ctx context.Context, device *android.Device, owner int, out io.Writer) error {
	message, err := device.Restore(ctx, owner)
	if message != "" {
		fmt.Fprintln(out, message)
	}
	return err
}
