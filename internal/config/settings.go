package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/arocomputer/tap/v2/internal/wire"
)

const maxIdleMs = 86400000

// Settings are the choices a person may make about how tap itself behaves.
type Settings struct {
	DeadlineMs     int
	IdleTimeoutMs  int
	SearchMaxBytes int
	CallLog        bool
	Daemon         bool
}

// Setting describes one of them: its name in the config, its default, and what it takes.
type Setting struct {
	Name, About, Default string
	// Env names an environment variable that wins over the config, or is empty.
	Env   string
	parse func(string) (any, error)
	apply func(*Settings, any)
}

// List holds every setting, in the order tap shows them.
var List = []Setting{
	{Name: "deadlineMs", Default: "5000", About: "how long an agent waits for a server to connect and list its tools",
		parse: whole(1, 1<<31-1), apply: func(s *Settings, v any) { s.DeadlineMs = v.(int) }},
	{Name: "idleTimeoutMs", Default: "300000", About: "how long a server nobody uses keeps running",
		parse: whole(0, maxIdleMs), apply: func(s *Settings, v any) { s.IdleTimeoutMs = v.(int) }},
	{Name: "searchMaxBytes", Default: "8192", About: "how large a search result may be",
		parse: whole(1024, 16<<20), apply: func(s *Settings, v any) { s.SearchMaxBytes = v.(int) }},
	{Name: "callLog", Default: "off", About: "keep a log of which tools were called, without their arguments",
		parse: toggle, apply: func(s *Settings, v any) { s.CallLog = v.(bool) }},
	{Name: "daemon", Default: "on", Env: "TAP_DAEMON", About: "share servers between agents through one background process",
		parse: toggle, apply: func(s *Settings, v any) { s.Daemon = v.(bool) }},
}

// Value is a setting as it stands: its text, and where that came from: "default", "config" or
// the environment variable's name.
type Value struct {
	Setting
	Text, From string
}

// Find returns the setting with this name.
func Find(name string) (Setting, bool) {
	i := slices.IndexFunc(List, func(s Setting) bool { return s.Name == name })
	if i < 0 {
		return Setting{}, false
	}
	return List[i], true
}

// Parse turns what a person typed into the value kept in the config, or says what is taken.
func (s Setting) Parse(text string) (any, error) { return s.parse(text) }

// Values lists every setting as it stands for this process.
func Values(path string) ([]Value, error) {
	root, err := load(path)
	if err != nil {
		return nil, err
	}
	return values(root.Get("settings"))
}

func values(block any) ([]Value, error) {
	kept, ok := block.(wire.Object)
	if block != nil && !ok {
		return nil, errors.New("config settings must be an object")
	}
	for _, f := range kept {
		if _, ok := Find(f.Name); !ok {
			return nil, fmt.Errorf("config has no setting %q", f.Name)
		}
	}
	out := make([]Value, len(List))
	for i, s := range List {
		out[i] = Value{s, s.Default, "default"}
		if kept.Has(s.Name) {
			text := fmt.Sprint(kept.Get(s.Name))
			parsed, err := s.parse(text)
			// A number or a toggle kept as a string is refused rather than guessed at.
			if _, quoted := kept.Get(s.Name).(string); err != nil || quoted {
				_, takes := s.parse("")
				return nil, fmt.Errorf("config setting %s takes %w", s.Name, takes)
			}
			out[i].Text, out[i].From = show(parsed), "config"
		}
		if parsed, err := s.parse(os.Getenv(s.Env)); s.Env != "" && err == nil {
			out[i].Text, out[i].From = show(parsed), s.Env
		}
	}
	return out, nil
}

func parseSettings(block any) (Settings, error) {
	var s Settings
	list, err := values(block)
	if err != nil {
		return s, err
	}
	for _, v := range list {
		parsed, _ := v.parse(v.Text)
		v.apply(&s, parsed)
	}
	return s, nil
}

// Set keeps a setting's value; nil removes it, which brings back the default.
func Set(path, name string, value any) error {
	return edit(path, func(root *wire.Object) error {
		block, _ := root.Get("settings").(wire.Object)
		if value == nil {
			block.Delete(name)
		} else {
			block.Set(name, value)
		}
		if len(block) == 0 {
			root.Delete("settings")
		} else {
			root.Set("settings", block)
		}
		return nil
	})
}

// show writes a value as a person types it.
func show(v any) string {
	if on, ok := v.(bool); ok {
		return map[bool]string{true: "on", false: "off"}[on]
	}
	return fmt.Sprint(v)
}

func toggle(text string) (any, error) {
	switch text {
	case "on", "true":
		return true, nil
	case "off", "false":
		return false, nil
	}
	return nil, errors.New("on or off")
}

// whole takes a whole number from low to high.
func whole(low, high int) func(string) (any, error) {
	return func(text string) (any, error) {
		n, err := strconv.Atoi(text)
		if err != nil || n < low || n > high {
			return nil, fmt.Errorf("a whole number from %d to %d", low, high)
		}
		return n, nil
	}
}
