package android

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/atomicfile"
)

const (
	statePrefix = "phone-"
	stateSuffix = ".json"
)

type state struct {
	Serial    string            `json:"serial"`
	Owner     int               `json:"owner"`
	Port      int               `json:"port"`
	Saved     map[string]string `json:"saved"`
	Restoring bool              `json:"restoring,omitempty"`
}

func (s state) address() string  { return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)) }
func (s state) endpoint() string { return "tcp:" + strconv.Itoa(s.Port) }

// StateFile names the snapshot of this serial. A hash also works for serials
// such as wireless debugging addresses containing ':' on Windows.
func StateFile(dir, serial string) string {
	return filepath.Join(dir, fmt.Sprintf("%s%x%s", statePrefix, sha256.Sum256([]byte(serial)), stateSuffix))
}

// Pending lists devices with a snapshot, including disconnected devices.
func Pending(dir string) ([]string, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var serials []string
	for _, file := range files {
		if len(file.Name()) != len(statePrefix)+2*sha256.Size+len(stateSuffix) ||
			!strings.HasPrefix(file.Name(), statePrefix) || !strings.HasSuffix(file.Name(), stateSuffix) {
			continue
		}
		old, err := load(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, err
		}
		if old != nil {
			serials = append(serials, old.Serial)
		}
	}
	return serials, nil
}

func load(file string) (*state, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var old state
	if err := json.Unmarshal(data, &old); err != nil {
		return nil, fmt.Errorf("read Android proxy settings in %s: %w", file, err)
	}
	if old.Serial == "" || StateFile(filepath.Dir(file), old.Serial) != file || old.Port < 1 || old.Port > 65535 {
		return nil, fmt.Errorf("invalid Android proxy settings in %s", file)
	}
	for _, key := range proxyKeys {
		if _, ok := old.Saved[key]; !ok {
			return nil, fmt.Errorf("missing %s in Android proxy settings in %s", key, file)
		}
	}
	return &old, nil
}

func (d *Device) save(s state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(d.file, data)
}
