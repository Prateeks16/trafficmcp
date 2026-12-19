package android

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

type settingsADB func(context.Context) (string, error)

func (f settingsADB) Run(ctx context.Context, _ string, _ ...string) (string, string, error) {
	value, err := f(ctx)
	return value, "", err
}

func TestWaitForProxyUpdate(t *testing.T) {
	delay := settingsADB(func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	saved := &state{Port: 8888}
	t.Run("deadline during settings get", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			device := Device{adb: delay}
			if err := device.waitForProxyUpdate(t.Context(), saved, ":0"); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("parent cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		device := Device{adb: settingsADB(func(ctx context.Context) (string, error) {
			cancel()
			return "", ctx.Err()
		})}
		if err := device.waitForProxyUpdate(ctx, saved, ":0"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})
	t.Run("adb failed", func(t *testing.T) {
		disconnected := errors.New("device disconnected")
		device := Device{adb: settingsADB(func(context.Context) (string, error) {
			return "", disconnected
		})}
		if err := device.waitForProxyUpdate(t.Context(), saved, ":0"); !errors.Is(err, disconnected) {
			t.Fatalf("got %v, want %v", err, disconnected)
		}
	})
}
