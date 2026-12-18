package android

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type deviceInfo struct {
	serial string
	state  string
}

// SelectDevice returns the requested device, or the only ready one.
func SelectDevice(ctx context.Context, adb ADB, serial string) (string, error) {
	output, err := run(ctx, adb, "", "devices", "-l")
	if err != nil {
		return "", err
	}
	var devices []deviceInfo
	var ready []string
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(line, "List of devices attached") || strings.HasPrefix(line, "*") {
			continue
		}
		device := deviceInfo{serial: fields[0], state: fields[1]}
		devices = append(devices, device)
		if device.serial == serial {
			if device.state != "device" {
				return "", fmt.Errorf("Android device %s is %s", serial, device.description())
			}
			return serial, nil
		}
		if device.state == "device" {
			ready = append(ready, device.serial)
		}
	}
	if serial != "" {
		return "", fmt.Errorf("Android device %s is not connected", serial)
	}
	if len(ready) == 1 {
		return ready[0], nil
	}
	if len(ready) > 1 {
		return "", fmt.Errorf("several Android devices are ready: %s. Choose one with -serial", strings.Join(ready, ", "))
	}
	var details []string
	for _, device := range devices {
		details = append(details, device.serial+": "+device.description())
	}
	if len(details) > 0 {
		return "", fmt.Errorf("no Android device is ready:\n  %s", strings.Join(details, "\n  "))
	}
	return "", fmt.Errorf("no Android device is connected. Enable USB debugging or connect with adb wireless debugging")
}

func (d deviceInfo) description() string {
	switch d.state {
	case "unauthorized":
		return "unauthorized (unlock the phone and accept its debugging prompt)"
	case "offline":
		return "offline (wait for Android to finish booting or reconnect the device)"
	default:
		return d.state
	}
}

// IsEmulator recognizes the usual serial or asks Android when it is connected
// under another name, for example an emulator connected over TCP.
func IsEmulator(ctx context.Context, adb ADB, serial string) bool {
	if number, ok := strings.CutPrefix(serial, "emulator-"); ok {
		if _, err := strconv.ParseUint(number, 10, 16); err == nil {
			return true
		}
	}
	value, err := run(ctx, adb, serial, "shell", "getprop", "ro.kernel.qemu")
	return err == nil && strings.TrimSpace(value) == "1"
}
