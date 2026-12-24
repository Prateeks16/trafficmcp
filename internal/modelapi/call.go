// Package modelapi reads captured calls to the API of a language model, and
// returns each one in the same neutral form: what the model got, what it
// answered, and how many tokens that took.
//
// It knows three formats, each as plain JSON and as an event stream:
//
//   - Anthropic Messages, platform.claude.com/docs/en/api/messages
//   - OpenAI Chat Completions, developers.openai.com/api/reference/resources/chat
//   - OpenAI Responses, developers.openai.com/api/reference/resources/responses
//
// Many other servers speak one of them, such as OpenRouter, Ollama, LM Studio and
// Azure. So the path and the shape of the request decide, and not the host.
//
// Everything here comes from other programs, and can be broken or hostile. What
// is not known gets skipped, and what is missing is said in Call.Notes. Nothing
// runs while traffic is captured, only when somebody looks at it.
package modelapi

import "time"

// Call is one exchange with a model.
type Call struct {
	Format   string // such as "OpenAI Responses"
	Provider string // such as "OpenAI", or the host if it is not a known one
	Model    string // the one that answered, or else the one that was asked for
	Streamed bool   // the reply came piece by piece

	System   string // the system prompt
	Tools    []Tool // what the model may call
	Messages []Message

	Reply      []Part
	StopReason string // as the server writes it, such as "end_turn"
	Error      string // what the server says went wrong

	Usage      *Usage        // nil if the reply does not say
	Cost       Cost          // at list prices
	FirstToken time.Duration // from the request to the first piece of the reply, or 0 if unknown

	Notes []string // what is missing here, and why
}

// Tool is a function that the program offers to the model.
type Tool struct {
	Name        string
	Description string
}

// Message is one step of the conversation so far.
type Message struct {
	Role  string // such as user, assistant or tool
	Parts []Part
}

// The kinds of a Part.
const (
	Text       = "text"
	Thinking   = "thinking" // empty if the server keeps it for itself
	ToolCall   = "tool_call"
	ToolResult = "tool_result"
	Other      = "other" // such as an image; Text describes it
)

// Part is a piece of a message.
type Part struct {
	Kind   string
	Text   string // of a tool call, its arguments as JSON
	Name   string // of the tool
	ID     string // connects the result of a tool with its call
	Failed bool   // a tool that reports an error
}

// Usage counts tokens. Input and Output include all the others, whatever the
// server does: OpenAI counts cached tokens as a part of the input, and Anthropic
// beside it.
type Usage struct {
	Input           int64
	Output          int64
	CacheRead       int64
	CacheWrite      int64 // all of them, also the ones below
	CacheWriteLong  int64 // kept for longer than usual, for a higher price
	Reasoning       int64 // a part of Output, or 0 if the server does not say
	tier            string
	isOpenAI        bool // whose replies say "priority" for the tier "fast"
	onlyInOneRegion bool // which costs more
}
