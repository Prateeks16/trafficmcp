package api

import (
	"net/http"

	"github.com/Prateeks16/trafficmcp/internal/network"
)

// networkAPI lets the user simulate a slow network. Agents cannot: they have the
// delay of a rule.
type networkAPI struct{ network *network.Network }

func (a *networkAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/network", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, a.state()) })
	mux.Handle("PUT /api/network", requireOwnPage(http.HandlerFunc(a.change)))
}

// networkJSON is what the page shows at all times, and what its form needs.
type networkJSON struct {
	network.Settings
	Name    string           `json:"name"`    // in words, with the numbers
	Version int              `json:"version"` // goes up with every change
	Presets []network.Preset `json:"presets"`
}

func (a *networkAPI) state() networkJSON {
	settings, version, _ := a.network.Now()
	return networkJSON{Settings: settings, Name: settings.String(), Version: version, Presets: network.Presets}
}

func (a *networkAPI) change(w http.ResponseWriter, r *http.Request) {
	var settings network.Settings
	if err := readJSON(r, &settings); err != nil {
		writeRuleError(w, err)
		return
	}
	if _, err := a.network.Set(settings); err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, a.state())
}
