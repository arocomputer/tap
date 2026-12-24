package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/arocomputer/tap/internal/config"
	"github.com/arocomputer/tap/internal/registry"
	"github.com/arocomputer/tap/internal/server"
	"github.com/arocomputer/tap/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// checkID refuses what cannot be a tool id before anything is contacted.
func checkID(command, id string) error {
	if name, tool, ok := strings.Cut(id, "."); !ok || name == "" || tool == "" {
		return wrong(command, "%q is not a tool id. An id is server.tool, as \"tap search\" prints it", id)
	}
	return nil
}

// lookUp finds one tool by its id.
func (s *shell) lookUp(b registry.Backend, id string) (*registry.Tool, error) {
	var found *registry.SearchResult
	err := s.during("Asking the server for the tool…", func() (err error) {
		found, err = b.Search(s.ctx, registry.SearchRequest{IDs: []string{id}})
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(found.Tools) == 0 {
		return nil, fmt.Errorf("%s is unavailable: %s", found.Unavailable[0].Server, found.Unavailable[0].Error)
	}
	return &found.Tools[0], nil
}

// inspect prints one tool's whole contract: its description and its schemas.
func (s *shell) inspect(args []string) error {
	fs := flags("inspect")
	local := fs.Bool("local", false, "")
	fs.Bool("json", true, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return wrong("inspect", "inspect takes the id of one tool, as \"tap search\" prints it")
	}
	if err := checkID("inspect", args[0]); err != nil {
		return err
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	tool, err := s.lookUp(b, args[0])
	if err != nil {
		return err
	}
	return s.json(tool)
}

// search prints the tools that match a query, as an agent would find them, or every tool of
// one server when only --server is given. It answers from the tool lists tap has saved, as an
// agent's tap does; --refresh asks the servers first.
func (s *shell) search(args []string) error {
	fs := flags("search")
	asJSON := fs.Bool("json", false, "")
	local := fs.Bool("local", false, "")
	limit := fs.Int("limit", 0, "")
	only := fs.String("server", "", "")
	refresh := fs.Bool("refresh", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if *limit < 0 || *limit > registry.MaxLimit {
		return wrong("search", "--limit takes a whole number from 1 to %d", registry.MaxLimit)
	}
	query := strings.TrimSpace(strings.Join(append(args, s.plain...), " "))
	if query == "" && *only == "" {
		return wrong("search", "search needs something to look for, or --server to list one server's tools")
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	var found *registry.SearchResult
	err = s.during("Asking the servers for their tools…", func() (err error) {
		found, err = b.Search(s.ctx, registry.SearchRequest{Query: query, Server: *only, Limit: *limit, Refresh: *refresh})
		return err
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return s.json(found)
	}
	for _, tool := range found.Tools {
		_ = s.say("%s", strings.TrimRight(tool.ID+"\n  "+strings.ReplaceAll(tool.Description, "\n", "\n  "), " \t\r\n"))
	}
	for _, id := range found.Names {
		_ = s.say("%s", id)
	}
	if len(found.Tools)+len(found.Names) == 0 && len(found.Unavailable) == 0 {
		if query == "" {
			_ = s.say("%s lists no tools.", *only)
		} else {
			_ = s.say("No tool matches %q. Try other words, or \"tap list\" for the servers.", query)
		}
	}
	if found.More > 0 {
		_ = s.say("(%d more; use other words or a higher --limit)", found.More)
	}
	for _, u := range found.Unavailable {
		_ = s.say("%s is unavailable: %s", u.Server, u.Error)
	}
	return nil
}

// call runs one tool and prints what it returns. A tool that reports an error exits 1.
func (s *shell) call(args []string) error {
	fs := flags("call")
	asJSON := fs.Bool("json", false, "")
	local := fs.Bool("local", false, "")
	raw := fs.String("args", "", "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	args = append(args, s.plain...)
	if len(args) == 0 || args[0] == "" {
		return wrong("call", "call needs the id of a tool, as \"tap search\" prints it")
	}
	id := args[0]
	if err := checkID("call", id); err != nil {
		return err
	}
	if *raw == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return errors.New("cannot read the arguments from standard input")
		}
		*raw = string(b)
	}
	values, err := toolArgs(*raw, args[1:])
	if err != nil {
		return err
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	var result *mcp.CallToolResult
	err = s.during("Calling "+id+"…", func() (err error) {
		result, err = b.Call(s.ctx, registry.CallRequest{Tool: id, Arguments: values, Client: "tap call"})
		return err
	})
	if err != nil {
		return err
	}
	if *asJSON {
		if err := s.json(result); err != nil {
			return err
		}
	} else {
		for _, content := range result.Content {
			if text, ok := content.(*mcp.TextContent); ok {
				_ = s.say("%s", text.Text)
			} else {
				b, _ := wire.JSON(content)
				_ = s.say("%s", b)
			}
		}
	}
	if result.IsError {
		return errors.New(id + " reported an error")
	}
	return nil
}

// toolArgs combines JSON arguments with KEY=VALUE strings, which replace the same keys.
// Numbers in the JSON keep their spelling.
func toolArgs(raw string, pairs []string) (json.RawMessage, error) {
	values := wire.Object{}
	if raw != "" {
		v, err := wire.Decode([]byte(raw))
		if err != nil {
			return nil, wrong("call", "--args is not valid JSON: %s", err)
		}
		o, ok := v.(wire.Object)
		if !ok {
			return nil, wrong("call", "--args must be a JSON object")
		}
		values = o
	}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, wrong("call", "an argument is KEY=VALUE, and %q is not that", pair)
		}
		values.Set(key, value)
	}
	return wire.JSON(values)
}

// pin offers tools to this machine's agents directly, beside search and call, or lists them.
func (s *shell) pin(args []string) error {
	args, err := parse(flags("pin"), args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		f, err := config.Load(s.path)
		if err != nil {
			return err
		}
		if len(f.Pins) == 0 {
			return s.say("No tools are pinned.")
		}
		rows := [][]string{}
		for _, id := range f.Pins {
			rows = append(rows, []string{id, "agents see it as " + server.PinName(id)})
		}
		s.table(rows)
		return nil
	}
	for _, id := range args {
		if err := checkID("pin", id); err != nil {
			return err
		}
	}
	b, err := s.open(false, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	for _, id := range args {
		if _, err := s.lookUp(b, id); err != nil {
			return err
		}
	}
	for _, id := range args {
		changed, err := config.Pin(s.path, id, true)
		if err != nil {
			return err
		}
		_ = s.say("%s", map[bool]string{true: "pinned " + id + "; agents see it as " + server.PinName(id), false: id + " is pinned already"}[changed])
	}
	s.hint("Each pinned tool's schema is loaded into every new session. Sessions that are running stay as they are.")
	return nil
}

// unpin leaves tools to search and call again.
func (s *shell) unpin(args []string) error {
	args, err := parse(flags("unpin"), args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return wrong("unpin", "unpin takes the ids of pinned tools")
	}
	for _, id := range args {
		changed, err := config.Pin(s.path, id, false)
		if err != nil {
			return err
		}
		if !changed {
			return fmt.Errorf("%s is not pinned", id)
		}
		_ = s.say("unpinned %s", id)
	}
	return nil
}
