package osint

import (
	"maps"
	"net"
	"slices"
	"strings"
)

// This file is for the desktops on Linux that keep their settings like GNOME.
// As in macos.go, there is no build tag, so that the tests run on every system.

// gnomeProxy uses the program gsettings. The values are in its own notation,
// with quotes around a text, such as 'manual'.
type gnomeProxy struct {
	run runner
}

const gnomeSchema = "org.gnome.system.proxy"

// gnomeKeys are the settings that we change, as schema and key. The mode is the
// last one, so that the proxy is complete at the moment when it is switched on.
var gnomeKeys = []string{
	gnomeSchema + ".http host", gnomeSchema + ".http port",
	gnomeSchema + ".https host", gnomeSchema + ".https port",
	gnomeSchema + " ignore-hosts",
	gnomeSchema + " mode",
}

// gnomeConnection is the only connection.
const gnomeConnection = "GNOME"

// usesGNOMESettings takes the value of XDG_CURRENT_DESKTOP, which can be a list
// like "ubuntu:GNOME".
func usesGNOMESettings(desktop string) bool {
	return slices.ContainsFunc(strings.Split(desktop, ":"), func(name string) bool {
		return name == "GNOME" || name == "Unity" || name == "Budgie" || name == "X-Cinnamon"
	})
}

func (p gnomeProxy) Read() (map[string]Settings, error) {
	settings := make(Settings)
	for _, name := range gnomeKeys {
		schema, key, _ := strings.Cut(name, " ")
		out, err := p.run("gsettings", "get", schema, key)
		if err != nil {
			return nil, err
		}
		settings[name] = strings.TrimSpace(out)
	}
	return map[string]Settings{gnomeConnection: settings}, nil
}

func (p gnomeProxy) Write(_ string, s Settings) error {
	for _, name := range gnomeKeys {
		schema, key, _ := strings.Cut(name, " ")
		if _, err := p.run("gsettings", "set", schema, key, s[name]); err != nil {
			return err
		}
	}
	return nil
}

func (p gnomeProxy) Point(s Settings, address string) (Settings, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(s)
	for _, protocol := range []string{".http", ".https"} {
		out[gnomeSchema+protocol+" host"] = "'" + host + "'"
		out[gnomeSchema+protocol+" port"] = port
	}
	out[gnomeSchema+" ignore-hosts"] = "['localhost', '127.0.0.0/8', '::1']"
	out[gnomeSchema+" mode"] = "'manual'"
	return out, nil
}

func (p gnomeProxy) Uses(s Settings, address string) bool {
	if s[gnomeSchema+" mode"] != "'manual'" {
		return false
	}
	for _, protocol := range []string{".http", ".https"} {
		host := strings.Trim(s[gnomeSchema+protocol+" host"], "'")
		if net.JoinHostPort(host, s[gnomeSchema+protocol+" port"]) == address {
			return true
		}
	}
	return false
}
