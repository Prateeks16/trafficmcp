package engine

import (
	"strings"

	"github.com/sirupsen/logrus"
)

// SetVerbose chooses what go-mitmproxy logs to stderr: everything, or only
// warnings and errors. It applies to the whole program, because go-mitmproxy
// uses the global logger of logrus.
func SetVerbose(verbose bool) {
	if verbose {
		logrus.SetLevel(logrus.DebugLevel)
		logrus.SetFormatter(&logrus.TextFormatter{})
		return
	}
	logrus.SetLevel(logrus.WarnLevel)
	logrus.SetFormatter(&shortFormatter{})
}

// shortFormatter leaves out the stack traces that go-mitmproxy adds to ordinary
// network errors, such as a client that disconnects in the middle of a response.
type shortFormatter struct {
	logrus.TextFormatter
}

func (f *shortFormatter) Format(entry *logrus.Entry) ([]byte, error) {
	// Warnings keep theirs: go-mitmproxy uses those for panics, which are bugs.
	if entry.Level == logrus.ErrorLevel {
		entry.Message, _, _ = strings.Cut(entry.Message, "\ngoroutine ")
	}
	return f.TextFormatter.Format(entry)
}
