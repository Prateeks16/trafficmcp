// Package rules has the rules that change traffic: what a rule looks like, which
// requests it is for, and the list of all rules. Package engine does what they
// say.
//
// How several rules work together:
//
//   - Every rule is compared with the request as the client sent it. What another
//     rule has changed does not count.
//   - The rules that match do their work from top to bottom. If two set the same
//     header, the lower one wins.
//   - The first one that answers the request itself (mock, map local or block)
//     ends it. The server and the rules below it never see the request, and no
//     rule changes the made-up answer.
//   - Of several rules that send the request to another server (map remote), the
//     first one counts.
//   - A request stops at a breakpoint (pause) once, wherever the rule is in the
//     list: after all changes, right before it is sent. So what the user sees
//     there is what goes out. If a rule further down answers the request, it stops
//     before that; a rule further up that answers it comes first, as always. A
//     response stops after all changes too, right before the client gets it.
//     Made-up answers do not stop.
//
// Rules do not apply to WebSocket connections and passthrough tunnels.
package rules

import (
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// Rule is one rule. In a file, it looks like this:
//
//	{
//	  "name": "Mock the login",
//	  "match": {"host": "api.example.com", "path": "/login", "method": "POST"},
//	  "actions": {"mock": {"status": 200, "body": "{\"ok\":true}"}}
//	}
type Rule struct {
	ID      string  `json:"id,omitempty"` // such as "r3"; the Set chooses it
	Name    string  `json:"name"`
	Off     bool    `json:"off,omitempty"`
	By      Maker   `json:"by,omitempty"`
	Match   Match   `json:"match"`
	Actions Actions `json:"actions"`
}

// Maker says who made a rule. A coding agent can do less than the user, see
// checkAgent.
type Maker string

const (
	User  Maker = "user"
	Agent Maker = "agent"
)

// Match says which requests a rule is for. All parts that are given must fit,
// and an empty one fits everything.
type Match struct {
	Host           string `json:"host,omitempty"`            // api.example.com, *.example.com or localhost:3000
	Path           string `json:"path,omitempty"`            // without the query; * stands for any text
	PathRegex      string `json:"path_regex,omitempty"`      // instead of Path
	Method         string `json:"method,omitempty"`          //
	Header         string `json:"header,omitempty"`          // the name of a request header that must be there
	HeaderContains string `json:"header_contains,omitempty"` // a text in its value; upper and lower case are equal
	Status         string `json:"status,omitempty"`          // 404 or 4xx; only for actions on responses
}

// Actions says what a rule does. It has at least one, and the first four exclude
// each other.
type Actions struct {
	Mock      *Mock     `json:"mock,omitempty"`
	MapLocal  *MapLocal `json:"map_local,omitempty"`
	Block     bool      `json:"block,omitempty"`      // answers 403
	MapRemote string    `json:"map_remote,omitempty"` // http://localhost:3000, maybe with a path to put in front

	SetRequestHeaders    []Header             `json:"set_request_headers,omitempty"`
	RemoveRequestHeaders []string             `json:"remove_request_headers,omitempty"`
	ReplaceInRequest     []redact.Replacement `json:"replace_in_request,omitempty"`

	SetResponseHeaders    []Header             `json:"set_response_headers,omitempty"`
	RemoveResponseHeaders []string             `json:"remove_response_headers,omitempty"`
	ReplaceInResponse     []redact.Replacement `json:"replace_in_response,omitempty"`

	Pause *Pause `json:"pause,omitempty"`

	DelayMS int `json:"delay_ms,omitempty"` // before the request goes on, or the response if there is a status to match
}

// Pause is a breakpoint: what matches waits until the user lets it go on.
type Pause struct {
	At           string `json:"at"`                      // request, response or both
	LimitSeconds int    `json:"limit_seconds,omitempty"` // then it goes on by itself; 300 if it is missing
}

const (
	usualPause = 5 * 60
	maxPause   = 60 * 60
)

// Limit is how long something waits at most.
func (p *Pause) Limit() time.Duration { return time.Duration(p.LimitSeconds) * time.Second }

// PausesAt reports whether the rule stops this part, "request" or "response".
func (r *Rule) PausesAt(part string) bool {
	p := r.Actions.Pause
	return p != nil && (p.At == part || p.At == "both")
}

// Header is one header line. A list can have several with the same name.
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Mock is a made-up response.
type Mock struct {
	Status     int      `json:"status"`
	Headers    []Header `json:"headers,omitempty"`
	Body       string   `json:"body,omitempty"`
	BodyBase64 []byte   `json:"body_base64,omitempty"` // instead of Body, for one that is not text
}

// MapLocal is a response with a file as its body. The file is read again for
// each request, so changes of it count at once.
type MapLocal struct {
	File    string   `json:"file"`
	Status  int      `json:"status,omitempty"` // 200 if it is missing
	Headers []Header `json:"headers,omitempty"`
}

// The limits for rules. The lower ones are for those of agents.
const (
	MaxRules = 1000
	MaxBody  = 10 << 20 // of a mock
	maxDelay = 10 * 60 * 1000

	MaxAgentRules = 100
	MaxAgentBody  = 1 << 20   // of all texts of one rule together
	MaxAgentDelay = 60 * 1000 // of all rules together, for one request

	maxFile = 64 << 20 // of map local
)

// answers reports whether the rule answers requests itself.
func (a *Actions) answers() bool {
	return a.Mock != nil || a.MapLocal != nil || a.Block
}

// diverts reports whether the requests of this rule never get to their server.
func (a *Actions) diverts() bool {
	return a.answers() || a.MapRemote != ""
}

func (a *Actions) changesRequest() bool {
	return len(a.SetRequestHeaders)+len(a.RemoveRequestHeaders)+len(a.ReplaceInRequest) > 0
}

func (a *Actions) changesResponse() bool {
	return len(a.SetResponseHeaders)+len(a.RemoveResponseHeaders)+len(a.ReplaceInResponse) > 0
}
