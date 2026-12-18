package engine

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestSetVerbose(t *testing.T) {
	var out bytes.Buffer
	logrus.SetOutput(&out)
	t.Cleanup(func() {
		logrus.SetOutput(os.Stderr)
		SetVerbose(false)
	})
	// The same shape as the messages of go-mitmproxy.
	const trace = "\ngoroutine 1 [running]:\nmain.go:1"

	tests := []struct {
		name    string
		verbose bool
		log     func()
		want    []string
		not     []string
	}{
		{"quiet hides info", false, func() { logrus.Info("started") }, nil, []string{"started"}},
		{"quiet cuts the trace of an error", false, func() { logrus.Error("context canceled" + trace) }, []string{"context canceled"}, []string{"goroutine"}},
		{"quiet keeps the trace of a panic", false, func() { logrus.Warn("Recovered: oops" + trace) }, []string{"oops", "goroutine"}, nil},
		{"verbose shows debug", true, func() { logrus.Debug("details") }, []string{"details"}, nil},
		{"verbose keeps the trace", true, func() { logrus.Error("context canceled" + trace) }, []string{"goroutine"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			SetVerbose(tt.verbose)
			tt.log()
			for _, text := range tt.want {
				if !strings.Contains(out.String(), text) {
					t.Errorf("log %q does not contain %q", out.String(), text)
				}
			}
			for _, text := range tt.not {
				if strings.Contains(out.String(), text) {
					t.Errorf("log %q contains %q", out.String(), text)
				}
			}
		})
	}
}
