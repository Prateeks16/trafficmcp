// Package har reads and writes HTTP Archive 1.2 files.
package har

import (
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

type Log struct {
	Version string  `json:"version"`
	Creator Creator `json:"creator"`
	Entries []Entry `json:"entries"`
}

type Creator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Entry struct {
	Started    time.Time `json:"startedDateTime"`
	Time       float64   `json:"time"`
	Request    Request   `json:"request"`
	Response   Response  `json:"response"`
	Cache      struct{}  `json:"cache"`
	Timings    Timings   `json:"timings"`
	ServerIP   string    `json:"serverIPAddress,omitempty"`
	Connection string    `json:"connection,omitempty"`
	Comment    string    `json:"comment,omitempty"`
	Extras               // JSON has these fields next to the others

	// These two are what Chrome writes for a WebSocket connection.
	ResourceType string             `json:"_resourceType,omitempty"`
	Messages     []WebSocketMessage `json:"_webSocketMessages,omitempty"`
}

// Extras is what we know about an exchange and the format has no place for. A
// name that starts with "_" is allowed for that. Package saz writes them too.
type Extras struct {
	Error        string `json:"_error,omitempty"`
	TunnelReason string `json:"_tunnelReason,omitempty"`

	// What rules did to this exchange, see store.Session.
	Rules    []store.RuleUse `json:"_rules,omitempty"`
	Answer   string          `json:"_answer,omitempty"` // mock, file, block or manual
	AskedURL string          `json:"_askedURL,omitempty"`
	Replay   bool            `json:"_replay,omitempty"` // sent again by an agent
	Sent     bool            `json:"_sent,omitempty"`   // sent by the user from the web UI
	Edited   string          `json:"_edited,omitempty"` // by the user at a breakpoint: request, response or both
	Paused   bool            `json:"_paused,omitempty"` // it waited at a breakpoint, for as long as timings.blocked
	Server   string          `json:"_server,omitempty"`
	Slowed   *Slowed         `json:"_slowed,omitempty"`  // if it went over a simulated slow network
	Process  string          `json:"_process,omitempty"` // only the name of the program, or replay, composer or phone

	WebSocket *WebSocketTotals `json:"_webSocketTotals,omitempty"`
}

// Slowed is a store.Slowdown.
type Slowed struct {
	Network string  `json:"network"`
	AddedMS float64 `json:"addedMs"` // a part of the time of the entry
}

// WebSocketMessage is a message in the format of Chrome.
type WebSocketMessage struct {
	Type   string  `json:"type"`            // send or receive
	Time   float64 `json:"time"`            // Unix time in seconds
	Opcode int     `json:"opcode"`          // 1 is text, 2 is binary
	Data   string  `json:"data"`            // binary data is in base64
	Size   int64   `json:"_size,omitempty"` // the full size, if Data was cut
}

// WebSocketTotals counts all messages. The entry can have fewer, because the
// store keeps only the newest ones.
type WebSocketTotals struct {
	Sent          int64  `json:"sent"`
	Received      int64  `json:"received"`
	SentBytes     int64  `json:"sentBytes"`
	ReceivedBytes int64  `json:"receivedBytes"`
	CloseCode     int    `json:"closeCode,omitempty"`
	CloseReason   string `json:"closeReason,omitempty"`
}

type Request struct {
	Method      string      `json:"method"`
	URL         string      `json:"url"`
	HTTPVersion string      `json:"httpVersion"`
	Cookies     []Cookie    `json:"cookies"`
	Headers     []Header    `json:"headers"`
	QueryString []Parameter `json:"queryString"`
	PostData    *PostData   `json:"postData,omitempty"`
	HeadersSize int64       `json:"headersSize"`
	BodySize    int64       `json:"bodySize"`
}

type Response struct {
	Status      int      `json:"status"`
	StatusText  string   `json:"statusText"`
	HTTPVersion string   `json:"httpVersion"`
	Cookies     []Cookie `json:"cookies"`
	Headers     []Header `json:"headers"`
	Content     Content  `json:"content"`
	RedirectURL string   `json:"redirectURL"`
	HeadersSize int64    `json:"headersSize"`
	BodySize    int64    `json:"bodySize"`
	Error       string   `json:"_error,omitempty"`
}

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Parameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Cookie struct {
	Name     string     `json:"name"`
	Value    string     `json:"value"`
	Path     string     `json:"path,omitempty"`
	Domain   string     `json:"domain,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
	HTTPOnly bool       `json:"httpOnly,omitempty"`
	Secure   bool       `json:"secure,omitempty"`
}

type PostData struct {
	MimeType  string      `json:"mimeType"`
	Text      string      `json:"text,omitempty"`
	Params    []Parameter `json:"params,omitempty"`
	Encoding  string      `json:"_encoding,omitempty"`
	WireBytes bool        `json:"_wireBytes,omitempty"`
}

type Content struct {
	Size        int64  `json:"size"`
	Compression *int64 `json:"compression,omitempty"`
	MimeType    string `json:"mimeType"`
	Text        string `json:"text,omitempty"`
	Encoding    string `json:"encoding,omitempty"`
	WireBytes   bool   `json:"_wireBytes,omitempty"`
}

type Timings struct {
	Blocked float64 `json:"blocked"`
	DNS     float64 `json:"dns"`
	Connect float64 `json:"connect"`
	Send    float64 `json:"send"`
	Wait    float64 `json:"wait"`
	Receive float64 `json:"receive"`
	SSL     float64 `json:"ssl"`
}
