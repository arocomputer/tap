// Package registry runs the MCP servers in tap's config: it starts them when they are needed,
// remembers what tools they have, searches those, and calls them.
//
// An Engine serves one config and is shared by every agent on the machine. Each agent has a
// Session with it, which carries the agent's directory and environment and owns the server
// processes that are not shared.
package registry

import (
	"context"
	"encoding/json"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Backend is what an agent or the command line can ask of tap's servers. A Session answers it
// in this process; the daemon's client answers it over a socket or the network.
type Backend interface {
	List(context.Context, ListRequest) ([]Service, error)
	Search(context.Context, SearchRequest) (*SearchResult, error)
	Call(context.Context, CallRequest) (*mcp.CallToolResult, error)
	Close()
}

// ListRequest asks about every server, or the one named. Without Saved or Refresh, only a
// server that has never been listed is contacted.
type ListRequest struct {
	Server string `json:"server,omitempty"`
	// Saved answers from what is remembered, contacting nothing.
	Saved bool `json:"saved,omitempty"`
	// Refresh asks the servers now.
	Refresh bool `json:"refresh,omitempty"`
}

// Service is one configured server as agents and people see it.
type Service struct {
	Server string `json:"server"`
	// About says in a few words what it is for: the user's, or tap's summary of its tools.
	About string `json:"about,omitempty"`
	// Tools counts the tools its policy lets agents use.
	Tools int `json:"tools"`
	// Error is why it could not be asked. Tools still counts what it had before.
	Error string `json:"error,omitempty"`
	// Saved marks an answer from memory rather than from the server just now.
	Saved bool `json:"saved,omitempty"`
	// Changed names tools whose definition is no longer the one first seen, as of ChangedAt.
	Changed   []string  `json:"changed,omitempty"`
	ChangedAt time.Time `json:"changedAt,omitzero"`
}

// SearchRequest finds tools by what they do, lists one server's tools, or looks up ids.
type SearchRequest struct {
	Query  string   `json:"query,omitempty"`
	Server string   `json:"server,omitempty"`
	IDs    []string `json:"ids,omitempty"`
	Limit  int      `json:"limit,omitempty"`
	// Refresh asks the servers for their tools before answering.
	Refresh bool `json:"refresh,omitempty"`
}

// SearchResult is what the agent reads, so it holds only what helps to pick and call a tool.
type SearchResult struct {
	Tools []Tool `json:"tools"`
	// Names lists a large server's tools by id alone, when describing them would not fit.
	Names []string `json:"names,omitempty"`
	// More counts matches left out.
	More int `json:"more,omitempty"`
	// Notes holds, by server, what a server says about using its tools. Servers write these.
	Notes       map[string]string `json:"serverNotes,omitempty"`
	Unavailable []Unavailable     `json:"unavailable,omitempty"`
	Hint        string            `json:"hint,omitempty"`
}

// Tool is one match. Without an InputSchema it is a summary, to be looked up by id.
type Tool struct {
	ID           string               `json:"id"`
	Description  string               `json:"description,omitempty"`
	InputSchema  any                  `json:"inputSchema,omitempty"`
	OutputSchema any                  `json:"outputSchema,omitempty"`
	Annotations  *mcp.ToolAnnotations `json:"annotations,omitempty"`
}

// Unavailable is a server whose tools could not be searched, and why.
type Unavailable struct {
	Server string `json:"server"`
	Error  string `json:"error"`
}

// CallRequest runs one tool.
type CallRequest struct {
	// Tool is the id, server.tool.
	Tool string `json:"tool"`
	// Arguments is a JSON object, passed on byte for byte.
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Meta      mcp.Meta        `json:"meta,omitempty"`
	// Client names the agent, for the call log.
	Client string `json:"client,omitempty"`
}

// Failure is a refusal or an error of tap's own, as opposed to one a tool reports.
type Failure struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Recovery string `json:"recovery,omitempty"`
	// Cause is the error underneath, such as a cancellation. It stays in this process.
	Cause error `json:"-"`
}

func (f *Failure) Error() string { return f.Message }

// Unwrap gives the cause.
func (f *Failure) Unwrap() error { return f.Cause }

func fail(code, message, recovery string) *Failure {
	return &Failure{Code: code, Message: message, Recovery: recovery}
}
