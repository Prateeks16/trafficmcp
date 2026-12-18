package osint

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/atomicfile"
)

// Switch turns the system proxy on and back off. While it is on, the old
// settings are in a state file. The file is written before anything changes and
// deleted after everything is back, so whoever finds one after a crash knows
// that there is something to restore, and what.
type Switch struct {
	System Proxy
	File   string // path of the state file
}

// StateFile returns the path of the state file in our config folder.
func StateFile(dir string) string {
	return filepath.Join(dir, "system-proxy.json")
}

// state is the content of the state file.
type state struct {
	Address string              `json:"address"` // of our proxy
	Owner   int                 `json:"owner"`   // the process ID of the trafficmcp that set it
	Saved   map[string]Settings `json:"saved"`   // the old settings of each connection
}

// Results of Restore, for messages to the user.
const (
	Restored      = "The system proxy settings are back to what they were."
	LeftAlone     = "The system proxy settings have been changed since trafficmcp set them, so they stay as they are."
	NothingToDo   = "" // there is no state file
	partlyChanged = "The system proxy settings are back to what they were, except for %s: changed since trafficmcp set them, so they stay as they are."
)

// AnyOwner makes Restore act for every owner.
const AnyOwner = 0

// On saves the settings of all connections and points them at our proxy. If
// that fails halfway, it puts everything back.
func (p *Switch) On(address string, owner int) error {
	old, err := p.load()
	if err != nil {
		return err
	}
	if old != nil {
		return fmt.Errorf("another trafficmcp, at %s, is the system proxy already. Stop it, or run \"trafficmcp proxy off\"", old.Address)
	}
	saved, err := p.System.Read()
	if err != nil {
		return fmt.Errorf("read the system proxy settings: %w", err)
	}
	// Work out everything that can be refused before the first change.
	changed := make(map[string]Settings)
	for name, settings := range saved {
		if changed[name], err = p.System.Point(settings, address); err != nil {
			return err
		}
	}
	if err := p.save(state{Address: address, Owner: owner, Saved: saved}); err != nil {
		return fmt.Errorf("save the system proxy settings: %w", err)
	}

	if err := p.apply(changed, address); err != nil {
		_, restoreErr := p.Restore(owner)
		return errors.Join(fmt.Errorf("set the system proxy: %w", err), restoreErr)
	}
	return nil
}

func (p *Switch) apply(changed map[string]Settings, address string) error {
	for _, name := range slices.Sorted(maps.Keys(changed)) {
		if err := p.System.Write(name, changed[name]); err != nil {
			return err
		}
	}
	// A company can manage these settings, and the system then ignores ours.
	now, err := p.System.Read()
	if err != nil {
		return err
	}
	for name := range changed {
		if !p.System.Uses(now[name], address) {
			return errors.New("the system did not accept the change")
		}
	}
	return nil
}

// Restore puts the saved settings back and deletes the state file. It returns
// one of the results above. It is safe to call at any time and any number of
// times: without a state file, it does nothing.
//
// A connection that no longer uses our proxy is left alone, because then the
// user has chosen something else in the meantime.
//
// With an owner other than AnyOwner, it acts only on a state file of that
// process. A watchdog can be late, and the file then belongs to a trafficmcp
// that has just started.
func (p *Switch) Restore(owner int) (string, error) {
	old, err := p.load()
	if err != nil || old == nil || (owner != AnyOwner && old.Owner != owner) {
		return NothingToDo, err
	}
	now, err := p.System.Read()
	if err != nil {
		return "", fmt.Errorf("read the system proxy settings: %w", err)
	}

	var changedByUser []string
	for _, name := range slices.Sorted(maps.Keys(old.Saved)) {
		current, exists := now[name]
		if !exists {
			continue // such as a network adapter that has been removed
		}
		if !p.System.Uses(current, old.Address) {
			changedByUser = append(changedByUser, name)
			continue
		}
		// On an error, the state file stays, so that the next start tries again.
		if err := p.System.Write(name, old.Saved[name]); err != nil {
			return "", fmt.Errorf("restore the system proxy settings: %w", err)
		}
	}
	if err := os.Remove(p.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	switch len(changedByUser) {
	case 0:
		return Restored, nil
	case len(old.Saved):
		return LeftAlone, nil
	default:
		return fmt.Sprintf(partlyChanged, strings.Join(changedByUser, ", ")), nil
	}
}

// RestoreLeftover is Restore for a trafficmcp that starts. A state file can
// have two reasons: the last trafficmcp was killed, or another one is running.
// Only the first is a leftover, and then nothing answers at its address.
func (p *Switch) RestoreLeftover() (string, error) {
	old, err := p.load()
	if err != nil || old == nil {
		return NothingToDo, err
	}
	if conn, err := net.DialTimeout("tcp", old.Address, 300*time.Millisecond); err == nil {
		conn.Close()
		return NothingToDo, nil
	}
	return p.Restore(AnyOwner)
}

// load returns nil if there is no state file.
func (p *Switch) load() (*state, error) {
	data, err := os.ReadFile(p.File)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var old state
	if err := json.Unmarshal(data, &old); err != nil {
		return nil, fmt.Errorf("the saved proxy settings in %s are damaged (%w). Check the proxy settings of your system, and delete the file", p.File, err)
	}
	return &old, nil
}

func (p *Switch) save(s state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(p.File, data)
}
