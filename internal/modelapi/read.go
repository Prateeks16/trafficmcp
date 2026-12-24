package modelapi

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxBody is the longest body that gets decoded, in bytes. Longer ones would take
// seconds and much memory.
const maxBody = 32 << 20 // 32 MB

// Is looks at the first few KB of a request, which have the names of the fields
// most of the time, and at more only if they are not there.
const (
	firstPeek = 32 << 10 // 32 KB
	maxPeek   = 1 << 20  // 1 MB
)

// format is one of the APIs. Its functions fill in a Call.
type format struct {
	name string
	path string // how the path of its URL ends
	key  string // a field that its requests always have
	// readRequest and readReply get one JSON object.
	readRequest func(*Call, object)
	readReply   func(*Call, object)
	newStream   func(*Call) stream
}

// stream puts a reply together from its events.
type stream interface {
	// add gets the data of the next event. It returns true if there is a piece of
	// the reply in it, and not only something about it.
	add(event object) bool
	// end is called after the last event. It returns false if the stream has
	// broken off before its end.
	end() bool
}

var formats = []format{
	{"Anthropic Messages", "/messages", "messages", readAnthropicRequest, readAnthropicReply, newAnthropicStream},
	{"OpenAI Chat Completions", "/chat/completions", "messages", readChatRequest, readChatReply, newChatStream},
	{"OpenAI Responses", "/responses", "input", readResponsesRequest, readResponsesReply, newResponsesStream},
}

// Is reports whether a session looks like a call to a model. It is fast enough to
// ask for every session: it reads a body only if the path is right, and does not
// decode the JSON in it.
func Is(s store.Session) bool {
	_, ok := formatOf(s)
	return ok
}

func formatOf(s store.Session) (format, bool) {
	if s.Method != http.MethodPost || s.WebSocket != nil {
		return format{}, false
	}
	path, _, _ := strings.Cut(s.URL, "?")
	path = strings.TrimSuffix(path, "/")
	for _, f := range formats {
		if strings.HasSuffix(path, f.path) {
			return f, f.hasShape(s)
		}
	}
	return format{}, false
}

// hasShape looks for the names of the fields. Other websites have paths that end
// in /messages or /responses too.
func (f format) hasShape(s store.Session) bool {
	start, err := s.ReadBody(true, firstPeek)
	if err != nil || len(start) == 0 {
		return false
	}
	if hasModel, hasKey := f.names(s, start); hasModel && hasKey {
		return true
	}
	if len(start) < firstPeek {
		return false // that was all of it
	}
	more, err := s.ReadBody(true, maxPeek)
	hasModel, hasKey := f.names(s, more)
	if len(more) >= maxPeek {
		// In a long request, one of them can come after the part that we look at.
		return err == nil && (hasModel || hasKey)
	}
	return err == nil && hasModel && hasKey
}

// names looks for the names of the fields in the start of a request.
func (f format) names(s store.Session, raw []byte) (hasModel, hasKey bool) {
	header := s.BodyHeaders(true)
	if len(header.Values("Content-Encoding")) > 0 {
		raw = []byte(body.Decode(raw, header).Text)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return false, false
	}
	// Azure has the model in the path, so chat requests may not name one. Their
	// path belongs to nothing else.
	hasKey = bytes.Contains(raw, []byte(`"`+f.key+`"`))
	hasModel = bytes.Contains(raw, []byte(`"model"`)) || (f.path == "/chat/completions" && hasKey)
	return hasModel, hasKey
}

// Read decodes a session. It returns false if that is not a call to a model.
func Read(s store.Session, prices *Prices) (Call, bool) {
	f, ok := formatOf(s)
	if !ok {
		return Call{}, false
	}
	c := Call{Format: f.name, Provider: provider(s.URL)}
	asked := ""
	if request, problem := readObject(s, true); problem != "" {
		c.note("The request cannot be decoded: " + problem + ".")
	} else {
		f.readRequest(&c, request)
		asked = request.text("model")
		c.Model = asked
	}
	c.readReply(s, f)
	c.Cost = prices.cost(c.Model, asked, c.Usage)
	return c, true
}

// ReadUsage is Read without the conversation, which is what takes long. It is for
// sums over many calls.
func ReadUsage(s store.Session, prices *Prices) (Call, bool) {
	f, ok := formatOf(s)
	if !ok {
		return Call{}, false
	}
	c := Call{Format: f.name, Provider: provider(s.URL)}
	raw, _ := s.ReadBody(true, maxBody)
	asked := modelIn(body.Decode(raw, s.BodyHeaders(true)).Text)
	c.Model = asked
	c.readReply(s, f)
	c.Cost = prices.cost(c.Model, asked, c.Usage)
	return c, true
}

func (c *Call) note(text string) { c.Notes = append(c.Notes, text) }

func (c *Call) readReply(s store.Session, f format) {
	if s.Status == 0 {
		return // there is none, and everybody shows that already
	}
	text, plain, problem := readText(s, false)
	switch {
	case problem != "":
		c.note("The reply cannot be decoded: " + problem + ".")
	case isEventStream(s.ResponseHeader, text):
		c.readStream(s, f, text, plain)
	default:
		reply, ok := parseObject(text)
		if !ok {
			c.note("The reply is not complete JSON, so it cannot be decoded.")
			return
		}
		c.Error = errorText(reply)
		f.readReply(c, reply)
	}
}

func (c *Call) readStream(s store.Session, f format, text string, plain bool) {
	c.Streamed = true
	pieces := f.newStream(c)
	started := false
	for data, end := range events(text) {
		event, ok := parseObject(data)
		if !ok {
			continue // such as "[DONE]", which only says that nothing follows
		}
		if c.Error == "" {
			c.Error = errorText(event)
		}
		if pieces.add(event) && !started {
			started = true
			if plain { // else these are not the offsets of the captured bytes
				c.FirstToken = s.ArrivedAt(end)
			}
		}
	}
	if !pieces.end() && c.Error == "" {
		c.note("The stream broke off before its end. This is what had arrived.")
	}
}

// readObject decodes a body that is one JSON object. The problem is "" if that
// worked.
func readObject(s store.Session, request bool) (value object, problem string) {
	text, _, problem := readText(s, request)
	if problem != "" {
		return nil, problem
	}
	value, ok := parseObject(text)
	if !ok {
		return nil, "it is not complete JSON"
	}
	return value, ""
}

// readText returns a body as text. plain says that these are the captured bytes
// as they are, without compression.
func readText(s store.Session, request bool) (text string, plain bool, problem string) {
	raw, err := s.ReadBody(request, maxBody+1)
	switch {
	case err != nil:
		return "", false, "it is no longer in memory"
	case len(raw) == 0:
		return "", false, "it is empty"
	case len(raw) > maxBody:
		return "", false, fmt.Sprintf("it has more than %d MB", maxBody>>20)
	}
	decoded := body.Decode(raw, s.BodyHeaders(request))
	if !decoded.IsText {
		return "", false, "it is " + decoded.Describe()
	}
	return decoded.Text, decoded.Text == string(raw), ""
}

// isEventStream goes by the header, and by the first line for servers that send a
// wrong one.
func isEventStream(header http.Header, text string) bool {
	if strings.HasPrefix(header.Get("Content-Type"), "text/event-stream") {
		return true
	}
	start := strings.TrimSpace(text[:min(len(text), 100)])
	return strings.HasPrefix(start, "data:") || strings.HasPrefix(start, "event:")
}

// errorText finds the error in a reply or in an event of a stream:
//
//	{"type": "error", "error": {"type": "overloaded_error", "message": "Overloaded"}}
//	{"error": {"message": "...", "type": "...", "code": "invalid_api_key"}}
//	{"error": "model not found"}
func errorText(reply object) string {
	if text := reply.text("error"); text != "" {
		return text
	}
	problem := reply.object("error")
	if problem == nil {
		return ""
	}
	message := problem.text("message")
	kind := problem.text("type")
	if kind == "" {
		kind = problem.text("code")
	}
	switch {
	case message == "" && kind == "":
		return "an error without a message"
	case message == "" || kind == "":
		return kind + message
	default:
		return kind + ": " + message
	}
}

// providers are the hosts of well-known APIs, with their subdomains.
var providers = map[string]string{
	"anthropic.com":    "Anthropic",
	"openai.com":       "OpenAI",
	"chatgpt.com":      "OpenAI",
	"openrouter.ai":    "OpenRouter",
	"openai.azure.com": "Azure",
	"azure.com":        "Azure",
	"deepseek.com":     "DeepSeek",
	"groq.com":         "Groq",
	"mistral.ai":       "Mistral",
	"x.ai":             "xAI",
}

func provider(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return "an unknown server"
	}
	host := strings.ToLower(parsed.Hostname())
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return "a server on this machine"
	}
	for name := host; name != ""; {
		if known, ok := providers[name]; ok {
			return known
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return host
}
