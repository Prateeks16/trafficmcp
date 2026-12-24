package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/filter"
)

type harArgs struct {
	Filter string `json:"filter,omitempty" jsonschema:"which requests to include"`
	Path   string `json:"path,omitempty" jsonschema:"new file path on the machine running trafficmcp; one that ends in .saz gets the format of Fiddler instead of HAR"`
}

func (t *tools) exportHAR(_ context.Context, args harArgs) (string, error) {
	f, err := filter.Parse(args.Filter)
	if err != nil {
		return "", err
	}
	file, err := openHAR(args.Path)
	if err != nil {
		return "", err
	}
	count, err := archive.ForFile(args.Path, archive.HAR).Export(t.source.Since(0), file, f, t.redactor)
	if err := errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return fmt.Sprintf("Exported %d entries to %q.\n", count, file.Name()), nil
}

func openHAR(path string) (*os.File, error) {
	if path == "" {
		return os.CreateTemp("", "trafficmcp-*.har")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
