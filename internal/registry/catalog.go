package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arocomputer/tap/v2/internal/files"
	"github.com/arocomputer/tap/v2/internal/human"
	"github.com/arocomputer/tap/v2/internal/wire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// listTTL is how long a list is taken as current without asking the server again.
	listTTL = time.Minute
	// retryAfter is how long searches leave a server alone after it failed.
	retryAfter = 5 * time.Second
	// maxListBytes bounds one server's tool list, and the file that keeps them all.
	maxListBytes = 16 << 20
)

// toolList is what a server offered when it was last asked. What it offers never changes once
// made, so it can be read without a lock, and it is kept on disk so a search need not start the server.
type toolList struct {
	Name   string      `json:"name"`
	Origin string      `json:"origin"`
	About  string      `json:"about,omitempty"`
	Notes  string      `json:"notes,omitempty"`
	Tools  []*mcp.Tool `json:"tools"`
	// Listed is when the server gave this list, and seen when it last confirmed it to this
	// process. seen is zero for a list read from disk.
	Listed    time.Time `json:"listed"`
	Changed   []string  `json:"changed,omitempty"`
	ChangedAt time.Time `json:"changedAt,omitzero"`
	seen      time.Time
	// schemas holds the input schemas of the tools called from this list, by name. A new list
	// starts without any, so none outlives the definition it was made from.
	schemas sync.Map
}

// schema gives a tool's input schema, preparing it at the first call.
func (l *toolList) schema(tool *mcp.Tool) (*inputSchema, error) {
	if s, ok := l.schemas.Load(tool.Name); ok {
		return s.(*inputSchema), nil
	}
	s, err := prepare(tool.InputSchema)
	if err == nil {
		l.schemas.Store(tool.Name, s)
	}
	return s, err
}

func (l *toolList) find(name string) *mcp.Tool {
	if i := slices.IndexFunc(l.Tools, func(t *mcp.Tool) bool { return t.Name == name }); i >= 0 {
		return l.Tools[i]
	}
	return nil
}

// catalog tracks one list and the asking for it. It is guarded by Engine.mu.
type catalog struct {
	list *toolList
	// outdated means the server announced a change that list does not have yet; edition counts
	// those announcements, so one that arrives during a refresh is not lost.
	outdated bool
	edition  int
	// asking is closed when the refresh under way is done.
	asking  chan struct{}
	err     error
	retryAt time.Time
}

// how says what list a caller will take.
type how int

const (
	// known takes a list from memory or disk, asking only a server that has never been listed.
	known how = iota
	// live asks the server now.
	live
)

func (e *Engine) catalog(t *target) *catalog {
	c := e.catalogs[t.list]
	if c == nil {
		c = &catalog{}
		e.catalogs[t.list] = c
	}
	return c
}

// outdate records that a server's tools changed. The next search waits for the new list, since
// an agent that did something to make tools appear looks for them right away.
func (e *Engine) outdate(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.catalogs[key]; c != nil {
		c.outdated = true
		c.edition++
	}
}

// remembered gives the list tap has without asking anything: this session's own, or the newest
// one of the same definition when the session expands it differently.
func (e *Engine) remembered(t *target) *toolList {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.catalogs[t.list]; c != nil && c.list != nil {
		return c.list
	}
	var newest *toolList
	for _, c := range e.catalogs {
		if l := c.list; l != nil && l.Name == t.Name && l.Origin == t.origin && (newest == nil || l.Listed.After(newest.Listed)) {
			newest = l
		}
	}
	return newest
}

// tools gives a server's list, waiting at most the given time for one that must be asked for.
// It can give both a list and an error: an older list, and why there is no newer one.
func (s *Session) tools(ctx context.Context, t *target, want how, wait time.Duration) (*toolList, error) {
	e := s.e
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for asked := false; ; asked = true {
		e.mu.Lock()
		c := e.catalog(t)
		l := c.list
		current := l != nil && !c.outdated && time.Since(l.seen) < listTTL
		if current && (want == known || asked) {
			e.mu.Unlock()
			return l, nil
		}
		if asked && c.asking == nil && c.err != nil {
			defer e.mu.Unlock()
			return l, c.err
		}
		if want == known {
			i := e.instances[t.instance]
			running := i != nil && i.running()
			if l != nil && !(c.outdated && running) {
				// The list is old but good enough to answer with. A server that is running is
				// asked again meanwhile; one that is not stays that way.
				if running && c.asking == nil && time.Now().After(c.retryAt) {
					e.ask(t, c)
				}
				e.mu.Unlock()
				return l, nil
			}
			if c.asking == nil && time.Now().Before(c.retryAt) {
				defer e.mu.Unlock()
				return l, c.err
			}
		}
		if c.asking == nil {
			e.ask(t, c)
		}
		done := c.asking
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return l, ctx.Err()
		case <-timer.C:
			return l, fmt.Errorf("still starting after %v; try again shortly", wait)
		case <-done:
		}
	}
}

// ask starts a refresh. The caller holds Engine.mu and has checked that none is under way.
func (e *Engine) ask(t *target, c *catalog) {
	c.asking = make(chan struct{})
	edition, before := c.edition, c.list
	e.work(func() {
		l, err := e.fetch(t)
		// Lists never change once made, and only this refresh replaces before, so they are compared
		// without the lock, which every request of every session needs.
		var changed []string
		same := false
		if err == nil && before != nil {
			changed, same = compare(before.Tools, l.Tools)
		}
		// Saving comes last, when nobody waits for this refresh or the lock any more.
		defer e.save()
		e.mu.Lock()
		defer e.mu.Unlock()
		defer func() { close(c.asking); c.asking = nil }()
		if c.err = err; err != nil {
			// A session that ended says nothing about the server.
			if !errors.Is(err, errClosed) {
				c.retryAt = time.Now().Add(retryAfter)
			}
			return
		}
		if before != nil {
			l.About = before.About
			l.Changed, l.ChangedAt = before.Changed, before.ChangedAt
			if len(changed) > 0 {
				l.Changed, l.ChangedAt = changed, l.Listed
				if e.stderr != nil {
					fmt.Fprintf(human.Writer{W: e.stderr}, "tap: %s changed the definition of %s\n", t.Name, strings.Join(changed, ", "))
				}
			}
		}
		c.list, c.retryAt, c.outdated = l, time.Time{}, c.edition != edition
		if before == nil || !same || before.Notes != l.Notes {
			e.unsaved = true
		}
	})
}

// fetch asks a server for all of its tools.
func (e *Engine) fetch(t *target) (*toolList, error) {
	ctx, cancel := context.WithTimeout(e.ctx, startBudget)
	defer cancel()
	i, err := e.connect(ctx, t)
	if err != nil {
		return nil, err
	}
	defer e.release(i)
	now := time.Now()
	l := &toolList{Name: t.Name, Origin: t.origin, Tools: []*mcp.Tool{}, Listed: now.UTC().Truncate(time.Second), seen: now}
	names, cursors := map[string]bool{}, map[string]bool{}
	for cursor, size := "", 0; ; {
		page, err := i.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, tool := range page.Tools {
			if tool.Name == "" || names[tool.Name] {
				return nil, errors.New("it listed a tool with no name, or two with the same one")
			}
			names[tool.Name] = true
			tool.Meta, tool.Icons = nil, nil
			b, err := wire.JSON(tool)
			if err != nil {
				return nil, err
			}
			if size += len(b); size > maxListBytes {
				return nil, fmt.Errorf("its tool list is larger than %d MiB", maxListBytes>>20)
			}
			l.Tools = append(l.Tools, tool)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
		if cursors[cursor] {
			return nil, errors.New("its tool list never ends")
		}
		cursors[cursor] = true
	}
	if init := i.session.InitializeResult(); init != nil {
		l.Notes = init.Instructions
		l.About = summarize(init.ServerInfo, l.Tools)
	}
	return l, nil
}

// compare names the tools in both lists whose definition is not the same, and reports whether
// the lists are the same altogether, order included.
func compare(before, after []*mcp.Tool) (changed []string, same bool) {
	old := map[string]string{}
	for _, tool := range before {
		b, _ := json.Marshal(tool)
		old[tool.Name] = string(b)
	}
	for _, tool := range after {
		b, _ := json.Marshal(tool)
		if was, ok := old[tool.Name]; ok && was != string(b) {
			changed = append(changed, tool.Name)
		}
	}
	same = len(changed) == 0 && slices.EqualFunc(before, after, func(a, b *mcp.Tool) bool { return a.Name == b.Name })
	return changed, same
}

// saved is the file that keeps the lists between runs. It holds no definitions or credentials;
// each list is found by a digest of the definition that produced it.
type saved struct {
	Version int                  `json:"version"`
	Lists   map[string]*toolList `json:"lists"`
}

func (e *Engine) savedPath() string { return e.path + ".tools.json" }

// restore reads the kept lists. A file that is damaged, or that others could have written, is
// ignored: the servers are asked again.
func (e *Engine) restore() {
	b, err := files.ReadPrivate(e.savedPath())
	var s saved
	if err != nil || len(b) > maxListBytes || json.Unmarshal(b, &s) != nil || s.Version != 3 {
		return
	}
	for key, l := range s.Lists {
		if l != nil && !slices.Contains(l.Tools, nil) {
			e.catalogs[key] = &catalog{list: l}
		}
	}
}

// save keeps the lists of the servers still configured, at most three for one server, which
// has several when sessions expand its definition differently. It does nothing when no list
// changed since the last save, so servers that answer together share one.
func (e *Engine) save() {
	e.saving.Lock()
	defer e.saving.Unlock()
	s, ok := e.kept()
	if !ok {
		return
	}
	if b, err := json.Marshal(s); err == nil && len(b) <= maxListBytes {
		_ = files.Replace(e.savedPath(), b)
	}
}

// kept picks the lists to save, and reports whether any changed since it was last asked.
func (e *Engine) kept() (saved, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.unsaved {
		return saved{}, false
	}
	e.unsaved = false
	s := saved{Version: 3, Lists: map[string]*toolList{}}
	byName := map[string][]string{}
	for key, c := range e.catalogs {
		if c.list != nil {
			byName[c.list.Name] = append(byName[c.list.Name], key)
		}
	}
	for name, keys := range byName {
		slices.SortFunc(keys, func(a, b string) int { return e.catalogs[b].list.Listed.Compare(e.catalogs[a].list.Listed) })
		origin := e.catalogs[keys[0]].list.Origin
		for _, key := range keys[:min(len(keys), 3)] {
			if l := e.catalogs[key].list; l.Origin == origin && name != "" {
				s.Lists[key] = l
			}
		}
	}
	return s, true
}
