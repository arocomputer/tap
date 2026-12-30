// Package config reads and edits tap's config file: the servers, tap's settings, the tools
// pinned for this machine's agents, and the remotes it is paired with. Edits keep everything
// else in the file as it was, and are atomic and serialized across processes.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/arocomputer/tap/v2/internal/files"
	"github.com/arocomputer/tap/v2/internal/wire"
)

// Path returns TAP_CONFIG, or ~/.tap/servers.json when it is empty.
func Path() string {
	p := os.Getenv("TAP_CONFIG")
	if p == "" {
		p = Home("~/.tap/servers.json")
	}
	if full, err := filepath.Abs(p); err == nil {
		return full
	}
	return p
}

// File is the whole config, checked. A server that is defined wrongly is kept with its Problem,
// so one mistake costs one server; anything else wrong fails the load.
type File struct {
	Servers  []Server
	Settings Settings
	// Pins are the ids of tools offered to agents directly, beside search and call.
	Pins    []string
	Remotes map[string]Remote
	// Selected names the remote in use, or is empty for this machine's own servers.
	Selected string
}

// Server returns the server with this name, or nil.
func (f *File) Server(name string) *Server {
	for i := range f.Servers {
		if f.Servers[i].Name == name {
			return &f.Servers[i]
		}
	}
	return nil
}

// Server is one MCP server as the config defines it, before any ${NAME} or ~ is expanded.
type Server struct {
	Name string `json:"-"`
	// Type is http or stdio, and may be left out: a url makes a server http.
	Type           string            `json:"type,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	BearerTokenEnv string            `json:"bearerTokenEnv,omitempty"`
	Command        []string          `json:"command,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Cwd            string            `json:"cwd,omitempty"`
	// About says in a few words what the server is for. Without it tap uses its own summary.
	About string `json:"about,omitempty"`
	// Shared lets every agent use one process of a stdio server. By default each agent session
	// gets its own, since many such servers hold state that belongs to whoever is using them.
	Shared bool `json:"shared,omitempty"`
	// KeepRunning starts the server along with tap, or with each session that has its own, and
	// never stops it for being idle.
	KeepRunning   bool   `json:"keepRunning,omitempty"`
	IdleTimeoutMs int    `json:"idleTimeoutMs,omitempty"`
	Policy        Policy `json:"policy,omitzero"`
	// Problem is why this definition cannot be used, or nil.
	Problem error `json:"-"`
}

// Stdio reports whether the server is a command tap runs rather than an address.
func (s *Server) Stdio() bool { return s.Type == "stdio" }

// Policy limits which of a server's tools exist as far as agents are concerned. It holds
// whatever the agent's own permissions say. Deny wins over allow.
type Policy struct {
	// Allow lists the only tools offered, as globs; nil offers all of them.
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// UnmarshalJSON refuses a rule that is present but not a list, which would otherwise read as
// no rule at all.
func (p *Policy) UnmarshalJSON(b []byte) error {
	var rules map[string][]string
	if err := json.Unmarshal(b, &rules); err != nil || rules == nil {
		return errors.New("policy must hold lists of tool names")
	}
	for name, patterns := range rules {
		if name != "allow" && name != "deny" {
			return fmt.Errorf("policy has no key %q; it takes allow and deny", name)
		}
		if patterns == nil {
			return fmt.Errorf("policy %s must be a list of tool names", name)
		}
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || pattern == "" {
				return fmt.Errorf("policy %s holds an invalid pattern", name)
			}
		}
	}
	p.Allow, p.Deny = rules["allow"], rules["deny"]
	return nil
}

// Allows reports whether a tool may be found and called. A name with a slash is refused: a
// glob's * does not match one, so a deny rule could miss it.
func (p Policy) Allows(tool string) bool {
	match := func(patterns []string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool { ok, _ := path.Match(pattern, tool); return ok })
	}
	return !strings.Contains(tool, "/") && !match(p.Deny) && (p.Allow == nil || match(p.Allow))
}

// ParseServer checks one definition. An unknown key is an error rather than ignored: a
// misspelled bearerTokenEnv would connect without the credential.
func ParseServer(name string, definition any) (*Server, error) {
	s := &Server{Name: name}
	b, err := wire.JSON(definition)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		var kind *json.UnmarshalTypeError
		switch {
		case errors.As(err, &kind) && kind.Field != "":
			return nil, fmt.Errorf("%s holds the wrong kind of value", kind.Field)
		case errors.As(err, &kind):
			return nil, errors.New("a server definition must be an object")
		}
		return nil, errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	if s.Type == "" {
		s.Type = "stdio"
		if s.URL != "" {
			s.Type = "http"
		}
	}
	switch {
	case s.Type != "http" && s.Type != "stdio":
		return nil, fmt.Errorf("type is http or stdio, not %q", s.Type)
	case s.Type == "http" && s.URL == "":
		return nil, errors.New("an http server needs a url")
	case s.Type == "stdio" && (len(s.Command) == 0 || s.Command[0] == ""):
		return nil, errors.New("a stdio server needs a command")
	case s.Type == "http" && (len(s.Command) > 0 || len(s.Env) > 0 || s.Cwd != "" || s.Shared || s.IdleTimeoutMs != 0):
		return nil, errors.New("command, env, cwd, shared and idleTimeoutMs are for stdio servers")
	case s.Type == "stdio" && (s.URL != "" || len(s.Headers) > 0 || s.BearerTokenEnv != ""):
		return nil, errors.New("url, headers and bearerTokenEnv are for http servers")
	case s.IdleTimeoutMs < 0 || s.IdleTimeoutMs > maxIdleMs:
		return nil, fmt.Errorf("idleTimeoutMs is a number from 1 to %d", maxIdleMs)
	}
	return s, nil
}

// CheckName refuses a server name that could not be told apart in a tool id or a list.
func CheckName(name string) error {
	if name == "" {
		return errors.New("a server needs a name")
	}
	if strings.Contains(name, ".") {
		return errors.New("a server name cannot hold a dot: tool ids are server.tool")
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r == 0x7f || strings.ContainsRune("/\\\"'`<>", r) }) || len(name) > 64 {
		return errors.New("a server name is up to 64 letters, digits, dashes and underscores")
	}
	return nil
}

// Load reads and checks the config. A missing file is an empty config.
func Load(path string) (*File, error) {
	root, err := load(path)
	if err != nil {
		return nil, err
	}
	return check(root)
}

// load reads the file with its order kept.
func load(path string) (wire.Object, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return wire.Object{{Name: "servers", Value: wire.Object{}}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", path)
	}
	v, err := wire.Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	root, ok := v.(wire.Object)
	if !ok {
		return nil, fmt.Errorf("%s must hold a JSON object", path)
	}
	if !root.Has("servers") {
		root.Set("servers", wire.Object{})
	}
	modernize(root)
	return root, nil
}

// modernize drops what tap 1 kept and this version has no use for, so an older config still
// loads. The next edit saves the file without it.
func modernize(root wire.Object) {
	if settings, ok := root.Get("settings").(wire.Object); ok {
		for _, name := range []string{"references", "retryAfterMs", "searchLimit", "start"} {
			settings.Delete(name)
		}
		root.Set("settings", settings)
	}
	servers, _ := root.Get("servers").(wire.Object)
	for i := range servers {
		definition, ok := servers[i].Value.(wire.Object)
		if !ok {
			continue
		}
		if definition.Get("start") == "start" && !definition.Has("keepRunning") {
			definition.Set("keepRunning", true)
		}
		definition.Delete("start")
		if policy, ok := definition.Get("policy").(wire.Object); ok {
			policy.Delete("referenceTo")
			definition.Set("policy", policy)
		}
		servers[i].Value = definition
	}
}

// check turns the file's contents into a File.
func check(root wire.Object) (*File, error) {
	f := &File{Remotes: map[string]Remote{}}
	servers, ok := root.Get("servers").(wire.Object)
	if !ok {
		return nil, errors.New("config servers must be an object")
	}
	for _, field := range servers {
		s, err := ParseServer(field.Name, field.Value)
		if err == nil {
			err = CheckName(field.Name)
		}
		if err != nil {
			s = &Server{Name: field.Name, Problem: err}
		}
		f.Servers = append(f.Servers, *s)
	}
	var err error
	if f.Settings, err = parseSettings(root.Get("settings")); err != nil {
		return nil, err
	}
	if err = into(root.Get("pins"), &f.Pins); err != nil {
		return nil, errors.New("config pins must be a list of tool ids")
	}
	if err = into(root.Get("remotes"), &f.Remotes); err != nil {
		return nil, errors.New("config remotes must be an object of remotes")
	}
	if root.Has("remote") {
		return nil, errors.New("the config uses a remote with a shared token, which tap no longer supports; run \"tap remote pair\" to pair with it, or \"tap remote off\"")
	}
	if err = into(root.Get("selectedRemote"), &f.Selected); err != nil {
		return nil, errors.New("config selectedRemote must be a remote's name")
	}
	if _, ok := f.Remotes[f.Selected]; f.Selected != "" && !ok {
		return nil, fmt.Errorf("config selects the remote %q, which it does not define", f.Selected)
	}
	return f, nil
}

// into decodes an optional value; an absent one leaves to as it is.
func into(value, to any) error {
	if value == nil {
		return nil
	}
	b, err := wire.JSON(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// edit changes the file under a lock and replaces it, writing through a symlink. A change that
// would leave a config tap refuses is not saved.
func edit(path string, change func(*wire.Object) error) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return files.Locked(path, func() error {
		root, err := load(path)
		if err != nil {
			return err
		}
		if err = change(&root); err != nil {
			return err
		}
		if _, err = check(root); err != nil {
			return err
		}
		b, err := wire.Pretty(root)
		if err != nil {
			return err
		}
		return files.Replace(path, append(b, '\n'))
	})
}

// editServers changes the servers alone.
func editServers(path string, change func(*wire.Object) error) error {
	return edit(path, func(root *wire.Object) error {
		servers, ok := root.Get("servers").(wire.Object)
		if !ok {
			return errors.New("config servers must be an object")
		}
		if err := change(&servers); err != nil {
			return err
		}
		root.Set("servers", servers)
		return nil
	})
}

// Put adds or replaces a server, reporting whether one by that name was there.
func Put(path, name string, definition any) (replaced bool, err error) {
	if err := CheckName(name); err != nil {
		return false, err
	}
	if _, err := ParseServer(name, definition); err != nil {
		return false, err
	}
	err = editServers(path, func(servers *wire.Object) error {
		replaced = servers.Has(name)
		servers.Set(name, definition)
		return nil
	})
	return replaced, err
}

// Remove deletes a server and the pins on its tools, reporting whether it was there.
func Remove(path, name string) (removed bool, err error) {
	err = edit(path, func(root *wire.Object) error {
		servers, _ := root.Get("servers").(wire.Object)
		removed = servers.Has(name)
		servers.Delete(name)
		root.Set("servers", servers)
		if pins, ok := root.Get("pins").([]any); ok {
			setList(root, "pins", slices.DeleteFunc(pins, func(pin any) bool {
				id, _ := pin.(string)
				return strings.HasPrefix(id, name+".")
			}))
		}
		return nil
	})
	return removed, err
}

// SetKey sets one key of a server's definition; a nil value removes it.
func SetKey(path, server, key string, value any) error {
	return editServers(path, func(servers *wire.Object) error {
		definition, ok := servers.Get(server).(wire.Object)
		if !ok {
			return fmt.Errorf("there is no server named %q", server)
		}
		if value == nil {
			definition.Delete(key)
		} else {
			definition.Set(key, value)
		}
		if _, err := ParseServer(server, definition); err != nil {
			return err
		}
		servers.Set(server, definition)
		return nil
	})
}

// Pin offers a tool to agents directly, or stops doing so, reporting whether that was a change.
func Pin(path, id string, on bool) (changed bool, err error) {
	err = edit(path, func(root *wire.Object) error {
		pins, _ := root.Get("pins").([]any)
		at := slices.Index(pins, any(id))
		changed = (at >= 0) != on
		if changed && on {
			pins = append(pins, id)
		} else if changed {
			pins = slices.Delete(pins, at, at+1)
		}
		setList(root, "pins", pins)
		return nil
	})
	return changed, err
}

// setList keeps an empty list out of the file.
func setList(root *wire.Object, key string, list []any) {
	if len(list) == 0 {
		root.Delete(key)
	} else {
		root.Set(key, list)
	}
}

var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Expand replaces each ${NAME} with what lookup gives for it, which is empty when unset.
func Expand(value string, lookup func(string) string) string {
	return variable.ReplaceAllStringFunc(value, func(s string) string { return lookup(s[2 : len(s)-1]) })
}

// Home expands a leading ~ or ~/.
func Home(value string) string {
	home, _ := os.UserHomeDir()
	if value == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(value, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return value
}
