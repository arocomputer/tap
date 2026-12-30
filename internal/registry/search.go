package registry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/discovery"
	"github.com/arocomputer/tap/v2/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultLimit = 8
	// MaxLimit is the most tools one search describes.
	MaxLimit = 25
	// fullMatches is how many of the best matches come with their schemas, so the agent can
	// usually call one right away instead of looking it up first.
	fullMatches = 3
	// maxNotes bounds what a server may say about using its tools.
	maxNotes = 2000
)

// Search finds tools. It answers from remembered lists, so it starts a server only when that
// one has never been listed.
func (s *Session) Search(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	if len(req.Query) > discovery.MaxQueryBytes {
		return nil, fail("invalid_arguments", fmt.Sprintf("the query is longer than %d bytes", discovery.MaxQueryBytes), "Use a few words.")
	}
	snap, err := s.e.load()
	if err != nil {
		return nil, err
	}
	servers, err := snap.scope(req)
	if err != nil {
		return nil, err
	}
	want, wait := known, time.Duration(snap.Settings.DeadlineMs)*time.Millisecond
	if req.Refresh {
		want, wait = live, 4*wait
	}
	lists, failures := make([]*toolList, len(servers)), make([]string, len(servers))
	each(servers, func(i int, server *config.Server) {
		if server.Problem != nil {
			failures[i] = "its definition is wrong: " + server.Problem.Error()
			return
		}
		l, err := s.tools(ctx, s.resolve(snap, server), want, wait)
		if lists[i] = l; l == nil && err != nil {
			failures[i] = Message(err)
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &SearchResult{Tools: []Tool{}}
	all, notes := []discovery.Tool{}, map[string]string{}
	for i, server := range servers {
		if failures[i] != "" {
			out.Unavailable = append(out.Unavailable, Unavailable{server.Name, failures[i]})
		}
		if lists[i] == nil {
			continue
		}
		notes[server.Name] = lists[i].Notes
		for _, tool := range lists[i].Tools {
			if server.Policy.Allows(tool.Name) {
				all = append(all, discovery.Tool{ID: server.Name + "." + tool.Name, Server: server.Name, Definition: tool})
			}
		}
	}
	switch {
	case len(req.IDs) > 0:
		return out, out.lookUp(req.IDs, all, notes)
	case req.Query == "":
		out.browse(all, snap.Settings.SearchMaxBytes)
		return out, nil
	}
	if !discovery.WithinLimits(len(all), req.Query) {
		return nil, fail("too_many_tools", "there are too many tools to search at once", "Name one server.")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	out.rank(discovery.Rank(all, req.Query), min(limit, MaxLimit), snap.Settings.SearchMaxBytes)
	if len(out.Tools) == 0 && len(out.Unavailable) == 0 {
		out.Hint = "Nothing matches. Try other words, or pass only server to see everything it has."
	}
	return out, nil
}

// scope picks the servers a search needs, so that it waits for no others: the ones its ids are
// from, the one it names, or the only one its query mentions.
func (snap *snapshot) scope(req SearchRequest) ([]*config.Server, error) {
	if len(req.IDs) > 0 {
		out := []*config.Server{}
		for _, id := range req.IDs {
			name, tool, err := splitID(id)
			if err != nil {
				return nil, err
			}
			found, err := snap.pick(name)
			if err != nil {
				return nil, err
			}
			if err := permitted(found[0], tool); err != nil {
				return nil, err
			}
			if !slices.Contains(out, found[0]) {
				out = append(out, found[0])
			}
		}
		return out, nil
	}
	name := req.Server
	if name == "" {
		for _, word := range discovery.Tokens(req.Query) {
			if snap.Server(word) == nil || word == name {
				continue
			}
			if name != "" {
				name = ""
				break
			}
			name = word
		}
	}
	return snap.pick(name)
}

// lookUp gives every tool asked for in full, whatever the size: the agent named them.
func (r *SearchResult) lookUp(ids []string, all []discovery.Tool, notes map[string]string) error {
	for _, id := range ids {
		i := slices.IndexFunc(all, func(t discovery.Tool) bool { return t.ID == id })
		if i < 0 {
			if len(r.Unavailable) > 0 {
				continue
			}
			server, _, _ := strings.Cut(id, ".")
			return unknownTool(id, slices.DeleteFunc(all, func(t discovery.Tool) bool { return t.Server != server }))
		}
		tool := full(all[i])
		tool.OutputSchema, tool.Annotations = all[i].Definition.OutputSchema, all[i].Definition.Annotations
		r.Tools = append(r.Tools, tool)
		if text := notes[all[i].Server]; text != "" {
			if r.Notes == nil {
				r.Notes = map[string]string{}
			}
			r.Notes[all[i].Server] = clip(text, maxNotes)
		}
	}
	return nil
}

// unknownTool says which tools the agent may have meant.
func unknownTool(id string, near []discovery.Tool) error {
	_, name, _ := strings.Cut(id, ".")
	recovery, ids := "Find it with search.", []string{}
	if ranked := discovery.Rank(near, name); len(ranked) > 0 {
		for _, m := range ranked[:min(len(ranked), 3)] {
			ids = append(ids, m.Tool.ID)
		}
		recovery = "Similar tools: " + strings.Join(ids, ", ") + "."
	} else if len(near) > 0 && len(near) <= 12 {
		for _, tool := range near {
			ids = append(ids, tool.ID)
		}
		recovery = "The tools there are: " + strings.Join(ids, ", ") + "."
	}
	return fail("unknown_tool", fmt.Sprintf("there is no tool %q", id), recovery)
}

// rank describes the best matches: the first few in full where they fit, the rest briefly.
func (r *SearchResult) rank(matches []discovery.Match, limit, budget int) {
	room := budget
	add := func(tool Tool) bool {
		b, _ := wire.JSON(tool)
		if len(b) > room {
			return false
		}
		room -= len(b) + 1
		r.Tools = append(r.Tools, tool)
		return true
	}
	for i, m := range matches {
		if i >= limit || !(i < fullMatches && add(full(m.Tool))) && !add(brief(m.Tool)) {
			r.More = len(matches) - i
			return
		}
	}
}

// browse shows everything a server has: described when that fits, else by id alone.
func (r *SearchResult) browse(all []discovery.Tool, budget int) {
	size := 0
	for _, t := range all {
		tool := brief(t)
		if len(all) <= fullMatches {
			tool = full(t)
		}
		b, _ := wire.JSON(tool)
		size += len(b) + 1
		r.Tools = append(r.Tools, tool)
	}
	if size <= budget {
		return
	}
	r.Tools, size = r.Tools[:0], 0
	for i, t := range all {
		if size += len(t.ID) + 3; size > budget {
			r.More = len(all) - i
			return
		}
		r.Names = append(r.Names, t.ID)
	}
}

// full gives what is needed to call a tool. $schema only names the dialect, so it is left out.
func full(t discovery.Tool) Tool {
	schema := t.Definition.InputSchema
	if o, ok := schema.(map[string]any); ok && o["$schema"] != nil {
		trimmed := make(map[string]any, len(o))
		for key, value := range o {
			if key != "$schema" {
				trimmed[key] = value
			}
		}
		schema = trimmed
	}
	return Tool{ID: t.ID, Description: describe(t.Definition), InputSchema: schema}
}

// brief gives enough to choose a tool by: the first sentence of its description.
func brief(t discovery.Tool) Tool {
	return Tool{ID: t.ID, Description: Brief(describe(t.Definition))}
}

// Brief is the first sentence of a description, on one line and no longer than a glance takes.
func Brief(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if end := strings.Index(text, ". "); end > 0 {
		text = text[:end+1]
	}
	return clip(text, 160)
}

func describe(tool *mcp.Tool) string {
	if tool.Description != "" {
		return tool.Description
	}
	return tool.Title
}

func clip(text string, limit int) string {
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

func splitID(id string) (server, tool string, err error) {
	server, tool, ok := strings.Cut(id, ".")
	if !ok || server == "" || tool == "" {
		return "", "", fail("invalid_arguments", fmt.Sprintf("%q is not a tool id", id), "An id is server.tool, as search gives it.")
	}
	return server, tool, nil
}

func permitted(server *config.Server, tool string) error {
	if server.Problem != nil {
		return fail("server_unavailable", server.Name+" is defined wrongly: "+server.Problem.Error(), "The user must fix tap's config.")
	}
	if !server.Policy.Allows(tool) {
		return fail("not_allowed", "the user's policy does not allow "+server.Name+"."+tool, "Only the user can change that; do not look for a way around it.")
	}
	return nil
}
