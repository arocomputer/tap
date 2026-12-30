package registry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/discovery"
	"github.com/arocomputer/tap/v2/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxSchemaHint is the largest input schema repeated to an agent that got the arguments wrong.
const maxSchemaHint = 4096

// Call runs one tool, once. The arguments are checked first, against the tools tap remembers:
// the server is asked for its list again only when they do not fit and the list is old.
func (s *Session) Call(ctx context.Context, req CallRequest) (*mcp.CallToolResult, error) {
	began := time.Now()
	snap, err := s.e.load()
	if err != nil {
		return nil, err
	}
	result, err := s.call(ctx, snap, req)
	if snap.Settings.CallLog {
		s.e.log.write(began, req, result, err)
	}
	return result, err
}

func (s *Session) call(ctx context.Context, snap *snapshot, req CallRequest) (*mcp.CallToolResult, error) {
	name, toolName, err := splitID(req.Tool)
	if err != nil {
		return nil, err
	}
	servers, err := snap.pick(name)
	if err != nil {
		return nil, err
	}
	if err := permitted(servers[0], toolName); err != nil {
		return nil, err
	}
	t := s.resolve(snap, servers[0])
	l, err := s.tools(ctx, t, known, startBudget)
	if l == nil {
		return nil, unavailable(t, err)
	}
	if len(req.Arguments) == 0 {
		req.Arguments = json.RawMessage("{}")
	}
	tool, err := l.check(t.Server, toolName, req.Arguments)
	if err != nil && time.Since(l.seen) > listTTL {
		if l, listErr := s.tools(ctx, t, live, startBudget); listErr == nil {
			tool, err = l.check(t.Server, toolName, req.Arguments)
		}
	}
	if err != nil {
		return nil, err
	}
	params := &mcp.CallToolParams{Name: toolName, Arguments: req.Arguments, Meta: wire.ForwardMeta(req.Meta)}
	var result *mcp.CallToolResult
	for again := false; ; again = true {
		i, err := s.e.connect(ctx, t)
		if err != nil {
			return nil, unavailable(t, err)
		}
		result, err = i.session.CallTool(ctx, params)
		s.e.release(i)
		if err == nil {
			break
		}
		var answer *jsonrpc.Error
		if ctx.Err() == nil && !errors.As(err, &answer) {
			s.e.mu.Lock()
			s.e.retire(i)
			s.e.mu.Unlock()
		}
		// A server that forgot the session, after a restart say, refuses a request without
		// looking at it, and the protocol has the client start a new session. That is the only
		// case where a call is sent twice.
		if errors.Is(err, mcp.ErrSessionMissing) && !again {
			continue
		}
		return nil, unknown(t, err)
	}
	if time.Since(l.seen) > listTTL {
		// The server is running now, so its list can be checked for the next search.
		_, _ = s.tools(ctx, t, known, 0)
	}
	if result.NeedsInput() {
		return nil, fail("input_required", t.Name+" asked for input that tap cannot pass on", "Use the server directly for this tool.")
	}
	// Some agents show only the content, so a result that has none repeats its data there.
	if len(result.Content) == 0 && result.StructuredContent != nil {
		b, _ := wire.JSON(result.StructuredContent)
		result.Content = []mcp.Content{&mcp.TextContent{Text: string(b)}}
	}
	// Hooks in the agent see one tool, call; this tells them which one really ran.
	about := map[string]any{"tool": req.Tool}
	if tool.Annotations != nil {
		about["annotations"] = tool.Annotations
	}
	result.Meta = wire.ForwardMeta(result.Meta)
	if result.Meta == nil {
		result.Meta = mcp.Meta{}
	}
	result.Meta["tap"] = about
	return result, nil
}

// check finds a tool and holds the arguments against its schema.
func (l *toolList) check(server *config.Server, name string, args json.RawMessage) (*mcp.Tool, error) {
	tool := l.find(name)
	if tool == nil {
		near := []discovery.Tool{}
		for _, other := range l.Tools {
			if server.Policy.Allows(other.Name) {
				near = append(near, discovery.Tool{ID: server.Name + "." + other.Name, Server: server.Name, Definition: other})
			}
		}
		return nil, unknownTool(server.Name+"."+name, near)
	}
	schema, err := l.schema(tool)
	if err != nil {
		return tool, err
	}
	err = schema.validate(args)
	var wrong *Failure
	if errors.As(err, &wrong) && wrong.Code == "invalid_arguments" {
		wrong.Recovery = "Look the tool up with search and ids for its input schema."
		if b, err := wire.JSON(tool.InputSchema); err == nil && len(b) <= maxSchemaHint {
			wrong.Recovery = "Its input schema: " + string(b)
		}
	}
	return tool, err
}

// unavailable is a call that never reached the server.
func unavailable(t *target, err error) error {
	return &Failure{"server_unavailable", t.Name + " is unavailable: " + Message(err), "Nothing was called.", err}
}

// unknown is a call that was sent and got no result: it may have done its work.
func unknown(t *target, err error) error {
	message := "the connection to " + t.Name + " failed during the call"
	var answer *jsonrpc.Error
	if errors.As(err, &answer) {
		message = t.Name + " failed the call: " + answer.Message
	}
	return &Failure{"call_outcome_unknown", message, "It may still have taken effect. Check before repeating it.", err}
}

// callLog appends one line per call: which tool, for whom, how it went and how long it took.
// It never holds arguments or results.
type callLog struct {
	path string
	mu   sync.Mutex
}

// maxLogBytes is when the log starts over, keeping the previous one beside it.
const maxLogBytes = 8 << 20

func (c *callLog) write(began time.Time, req CallRequest, result *mcp.CallToolResult, err error) {
	outcome := "ok"
	var failure *Failure
	switch {
	case errors.As(err, &failure):
		outcome = failure.Code
	case err != nil:
		outcome = "error"
	case result.IsError:
		outcome = "tool_error"
	}
	line, err := json.Marshal(struct {
		Time    time.Time `json:"time"`
		Tool    string    `json:"tool"`
		Client  string    `json:"client,omitempty"`
		Outcome string    `json:"outcome"`
		Ms      int64     `json:"ms"`
	}{began.UTC(), req.Tool, req.Client, outcome, time.Since(began).Milliseconds()})
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if st, err := os.Stat(c.path); err == nil && st.Size() > maxLogBytes {
		_ = os.Rename(c.path, c.path+".1")
	}
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}
