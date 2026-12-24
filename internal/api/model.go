package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/modelapi"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// modelJSON is a call to a language model, see package modelapi.
type modelJSON struct {
	Format       string        `json:"format"`
	Provider     string        `json:"provider"`
	Model        string        `json:"model"`
	Streamed     bool          `json:"streamed"`
	System       partText      `json:"system"`
	Tools        []toolJSON    `json:"tools"`
	Messages     []messageText `json:"messages"`
	Reply        []partText    `json:"reply"`
	StopReason   string        `json:"stop_reason"`
	Error        string        `json:"error"`
	FirstTokenMS int64         `json:"first_token_ms"` // 0 if it is not known
	Notes        []string      `json:"notes"`
	Cut          bool          `json:"cut"`     // older messages or the ends of long texts are missing
	Skipped      int           `json:"skipped"` // how many of the oldest messages
	usageJSON
}

// usageJSON has the tokens and the cost of a call.
type usageJSON struct {
	HasUsage   bool    `json:"has_usage"`
	Input      int64   `json:"input_tokens"` // with the two below
	CacheRead  int64   `json:"cache_read_tokens"`
	CacheWrite int64   `json:"cache_write_tokens"`
	Output     int64   `json:"output_tokens"`    // with the one below
	Reasoning  int64   `json:"reasoning_tokens"` // 0 if the server does not say
	HasCost    bool    `json:"has_cost"`
	CostUSD    float64 `json:"cost_usd"` // at list prices
	CostNote   string  `json:"cost_note"`
	OwnPrice   bool    `json:"own_price"`   // from the file of the user, not from the list
	PricesFrom string  `json:"prices_from"` // when the list was checked
}

type toolJSON struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type messageText struct {
	Role  string     `json:"role"`
	Parts []partText `json:"parts"`
}

type partText struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Name   string `json:"name,omitempty"`
	ID     string `json:"id,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

// room is how much of a conversation still fits into an answer, in bytes. A
// browser gets slow with more, see maxText.
type room struct {
	left int
	cut  bool
}

// text returns the start of a text that still fits. Each one also costs a little
// by itself, because a page can have too many empty ones too.
func (r *room) text(text string) string {
	r.left -= 100
	if len(text) > r.left {
		// The cut can go through a character, and ToValidUTF8 drops that part.
		text = strings.ToValidUTF8(text[:max(r.left, 0)], "")
		r.cut = true
	}
	r.left -= len(text)
	return text
}

func (r *room) part(part modelapi.Part) partText {
	return partText{Kind: part.Kind, Text: r.text(part.Text), Name: r.text(part.Name), ID: part.ID, Failed: part.Failed}
}

func (r *room) parts(parts []modelapi.Part) []partText {
	out := []partText{}
	for _, part := range parts {
		if r.left <= 0 {
			r.cut = true
			break
		}
		out = append(out, r.part(part))
	}
	return out
}

// newModelJSON returns nil if the session is no call to a model.
func (u *ui) newModelJSON(s store.Session) *modelJSON {
	c, ok := u.models.Read(s)
	if !ok {
		return nil
	}
	// The reply and the newest messages are what people look for, so they go first.
	space := &room{left: maxText}
	out := &modelJSON{
		Format: c.Format, Provider: c.Provider, Model: c.Model, Streamed: c.Streamed,
		Reply: space.parts(c.Reply), StopReason: c.StopReason, Error: c.Error,
		System:       partText{Kind: modelapi.Text, Text: space.text(c.System)},
		FirstTokenMS: c.FirstToken.Milliseconds(),
		Notes:        c.Notes,
		Tools:        []toolJSON{},
		Messages:     []messageText{},
		usageJSON:    u.newUsageJSON(c),
	}
	for i, message := range slices.Backward(c.Messages) {
		if space.left <= 0 {
			space.cut = true
			out.Skipped = i + 1
			break
		}
		out.Messages = append(out.Messages, messageText{Role: space.text(message.Role), Parts: space.parts(message.Parts)})
	}
	slices.Reverse(out.Messages)
	for _, tool := range c.Tools {
		if space.left <= 0 {
			space.cut = true
			break
		}
		out.Tools = append(out.Tools, toolJSON{Name: space.text(tool.Name), Description: space.text(tool.Description)})
	}
	out.Cut = space.cut
	return out
}

func (u *ui) newUsageJSON(c modelapi.Call) usageJSON {
	out := usageJSON{HasCost: c.Cost.Known, CostUSD: c.Cost.USD, OwnPrice: c.Cost.Own, CostNote: c.Cost.Why, PricesFrom: u.models.PricesFrom()}
	if c.Usage != nil {
		out.HasUsage = true
		out.Input, out.CacheRead, out.CacheWrite = c.Usage.Input, c.Usage.CacheRead, c.Usage.CacheWrite
		out.Output, out.Reasoning = c.Usage.Output, c.Usage.Reasoning
	}
	return out
}

// maxCalls keeps an answer of serveCalls quick, as it has to decode them.
const maxCalls = 500

// callJSON is one entry in the answer of GET /api/calls.
type callJSON struct {
	ID    uint64 `json:"id"`
	Model string `json:"model"`
	usageJSON
}

// serveCalls returns the tokens and the cost of some calls to models. The page
// asks for those whose sum it shows, and leaves out what it knows already.
func (u *ui) serveCalls(w http.ResponseWriter, r *http.Request) {
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(ids) > maxCalls {
		http.Error(w, fmt.Sprintf("at most %d IDs at once", maxCalls), http.StatusBadRequest)
		return
	}
	calls := []callJSON{}
	for _, text := range ids {
		id, err := parseNumber("each of the ids", text)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Context().Err() != nil {
			return // the page has gone
		}
		s, _ := u.store.Get(id) // it can have been dropped since
		if c, ok := u.models.Usage(s); ok {
			calls = append(calls, callJSON{ID: id, Model: c.Model, usageJSON: u.newUsageJSON(c)})
		}
	}
	writeJSON(w, calls)
}
