package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Prateeks16/trafficmcp/internal/android"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/osint"
)

// newSwitch returns the switch for the proxy settings of this system. The error
// is an *osint.ManualError if trafficmcp cannot change them.
func newSwitch() (*osint.Switch, error) {
	system, err := osint.SystemProxy()
	if err != nil {
		return nil, err
	}
	dir, err := ca.DefaultDir()
	if err != nil {
		return nil, err
	}
	return &osint.Switch{System: system, File: osint.StateFile(dir)}, nil
}

// restoreLeftover cleans up after a trafficmcp that was killed together with its
// watchdog, for example by a power cut. A problem with that is no reason not to
// start, so it only prints it.
func restoreLeftover(messages io.Writer) {
	proxySwitch, err := newSwitch()
	if err != nil {
		return // then no earlier trafficmcp could change anything either
	}
	report(messages, proxySwitch.RestoreLeftover)
}

// report runs one of the restore functions and prints the result.
func report(messages io.Writer, restore func() (string, error)) {
	message, err := restore()
	if err != nil {
		message = fmt.Sprintf("Warning: %v", err)
	}
	if message != osint.NothingToDo {
		fmt.Fprintln(messages, message)
	}
}

// turnOn makes us the system proxy, and returns the function that undoes it.
func turnOn(proxySwitch *osint.Switch, address string, startWatchdog func(stateFile string) (io.Closer, error), messages io.Writer) (turnOff func(), err error) {
	// The watchdog comes first, so that there is no moment without one.
	watchdog, err := startWatchdog(proxySwitch.File)
	if err != nil {
		return nil, fmt.Errorf("start the watchdog, which restores the system proxy if trafficmcp gets killed: %w", err)
	}
	owner := os.Getpid()
	if err := proxySwitch.On(address, owner); err != nil {
		watchdog.Close()
		return nil, err
	}
	return func() {
		report(messages, func() (string, error) { return proxySwitch.Restore(owner) })
		watchdog.Close() // it ends now, and finds nothing left to do
	}, nil
}

// useSystemProxy does what the flag -system-proxy says. The caller has to call
// the returned function at the end.
func (a *app) useSystemProxy(wanted bool, messages io.Writer) (turnOff func(), err error) {
	if !wanted {
		return func() {}, nil
	}
	proxySwitch, err := newSwitch()
	var manual *osint.ManualError
	if errors.As(err, &manual) {
		fmt.Fprintf(messages, "\ntrafficmcp cannot change the proxy settings of this system by itself.\n%s", manual.Steps)
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	turnOff, err = turnOn(proxySwitch, a.proxyListener.Addr().String(), osint.StartWatchdog, messages)
	if err == nil {
		fmt.Fprintln(messages, "System proxy:   on, until trafficmcp ends")
	}
	return turnOff, err
}

// proxyCommand is "trafficmcp proxy off".
func proxyCommand(args []string) error {
	if len(args) != 1 || args[0] != "off" {
		return errors.New("the only proxy command is \"trafficmcp proxy off\"; to switch it on, run \"trafficmcp start -system-proxy\"")
	}
	proxySwitch, err := newSwitch()
	if err != nil {
		return err
	}
	return proxyOff(proxySwitch, os.Stdout)
}

func proxyOff(proxySwitch *osint.Switch, out io.Writer) error {
	message, err := proxySwitch.Restore(osint.AnyOwner)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, cmp.Or(message, "There is nothing to restore: trafficmcp has not changed the system proxy."))
	return nil
}

// watchdog is the command that osint.StartWatchdog runs. It has no terminal, so
// it leaves its message in a file.
func watchdog(args []string) error {
	flags := flag.NewFlagSet("watchdog", flag.ExitOnError)
	parent := flags.Int("pid", 0, "process `ID` of the trafficmcp to watch, which holds the other end of our input")
	stateFile := flags.String("state", "", "`path` of the state file")
	adb := flags.String("adb", "", "adb executable for an Android session")
	serial := flags.String("serial", "", "device serial for an Android session")
	parse(flags, args)
	if *parent == 0 || *stateFile == "" {
		return errors.New("the watchdog is started by trafficmcp when it changes proxy settings")
	}
	restore := func() (string, error) {
		system, err := osint.SystemProxy()
		if err != nil {
			return "", err
		}
		return (&osint.Switch{System: system, File: *stateFile}).Restore(*parent)
	}
	if *serial != "" || *adb != "" {
		dir := filepath.Dir(*stateFile)
		if *serial == "" || !filepath.IsAbs(*adb) || android.StateFile(dir, *serial) != *stateFile {
			return errors.New("invalid Android watchdog arguments")
		}
		restore = func() (string, error) {
			return restorePhoneAfterExit(android.Executable(*adb), dir, *serial, *parent)
		}
	}
	message, err := osint.WatchRestore(os.Stdin, restore)
	if err != nil {
		message = fmt.Sprintf("Error: %v", err)
	}
	if message == osint.NothingToDo {
		return nil // the parent has ended normally
	}
	log := filepath.Join(filepath.Dir(*stateFile), "watchdog.log")
	file, logErr := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if logErr != nil {
		return errors.Join(err, logErr)
	}
	_, logErr = fmt.Fprintln(file, "Watchdog:", message)
	return errors.Join(err, logErr, file.Close())
}

func restorePhoneAfterExit(adb android.ADB, dir, serial string, parent int) (string, error) {
	device, err := android.Open(adb, dir, serial)
	if err != nil {
		return "", err
	}
	defer device.Close()
	return device.Restore(context.Background(), parent)
}
