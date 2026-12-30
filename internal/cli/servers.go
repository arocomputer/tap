package cli

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/agents"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/arocomputer/tap/v2/internal/remote"
	"github.com/arocomputer/tap/v2/internal/wire"
)

// pairs turns KEY=VALUE flags into an object, in the order given.
func pairs(command, name string, values []string) (wire.Object, error) {
	o := wire.Object{}
	for _, value := range values {
		key, text, ok := strings.Cut(value, "=")
		if !ok || key == "" {
			return nil, wrong(command, "--%s takes KEY=VALUE, and %q is not that", name, value)
		}
		o.Set(key, text)
	}
	return o, nil
}

// edit changes a server where the command works: on the selected remote or here.
func (s *shell) edit(change remote.Edit) (existed bool, err error) {
	if s.remote != nil {
		return s.remote.Edit(s.ctx, change)
	}
	return remote.Apply(s.path, change)
}

// add saves one server: an address for an HTTP server, or the command after -- for a stdio one.
func (s *shell) add(args []string) error {
	fs := flags("add")
	var envs, headers, allow, deny repeated
	fs.Var(&envs, "env", "")
	fs.Var(&headers, "header", "")
	fs.Var(&allow, "allow-tool", "")
	fs.Var(&deny, "deny-tool", "")
	cwd := fs.String("cwd", "", "")
	bearer := fs.String("bearer-token-env", "", "")
	about := fs.String("about", "", "")
	idle := fs.Int("idle-timeout-ms", 0, "")
	shared := fs.Bool("shared", false, "")
	keep := fs.Bool("keep-running", false, "")
	local := fs.Bool("local", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "" {
		return wrong("add", "add needs a name for the server")
	}
	name := args[0]
	if err := config.CheckName(name); err != nil {
		return wrong("add", "%s", err)
	}
	env, err := pairs("add", "env", envs)
	if err != nil {
		return err
	}
	header, err := pairs("add", "header", headers)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	refuse := func(why string, names ...string) error {
		for _, name := range names {
			if given[name] {
				return wrong("add", "--%s is for %s", name, why)
			}
		}
		return nil
	}
	def := wire.Object{}
	switch {
	case s.split:
		if len(s.plain) == 0 {
			return wrong("add", "nothing follows --; the server's command goes there")
		}
		if len(args) > 1 {
			return wrong("add", "%q stands before --, where only the name and flags go", args[1])
		}
		if err := refuse("an address, not a command", "header", "bearer-token-env"); err != nil {
			return err
		}
		def = wire.Object{{Name: "type", Value: "stdio"}, {Name: "command", Value: s.plain}}
	case len(args) == 2:
		at, err := url.Parse(args[1])
		if err != nil || at.Host == "" || at.Scheme != "http" && at.Scheme != "https" {
			return wrong("add", "%q is not an http or https address. For a command, put it after --", args[1])
		}
		if err := refuse("a command, not an address", "env", "cwd", "idle-timeout-ms", "shared"); err != nil {
			return err
		}
		def = wire.Object{{Name: "type", Value: "http"}, {Name: "url", Value: args[1]}}
	case len(args) == 1:
		return wrong("add", "add needs the server's address, or its command after --")
	default:
		return wrong("add", "add takes one address; %q is one too many. A command goes after --", args[2])
	}
	for _, f := range []struct {
		key   string
		value any
		set   bool
	}{{"env", env, len(env) > 0}, {"headers", header, len(header) > 0}, {"cwd", *cwd, *cwd != ""}, {"bearerTokenEnv", *bearer, *bearer != ""},
		{"about", *about, *about != ""}, {"shared", true, *shared}, {"keepRunning", true, *keep}, {"idleTimeoutMs", *idle, given["idle-timeout-ms"]}} {
		if f.set {
			def.Set(f.key, f.value)
		}
	}
	policy := wire.Object{}
	for _, rule := range []struct {
		flag, key string
		patterns  []string
	}{{"allow-tool", "allow", allow}, {"deny-tool", "deny", deny}} {
		for _, pattern := range rule.patterns {
			if _, err := path.Match(pattern, ""); err != nil || pattern == "" {
				return wrong("add", "--%s takes a pattern like \"read_*\", and %q is not one", rule.flag, pattern)
			}
		}
		if len(rule.patterns) > 0 {
			policy.Set(rule.key, rule.patterns)
		}
	}
	if len(policy) > 0 {
		def.Set("policy", policy)
	}
	server, err := config.ParseServer(name, def)
	if err != nil {
		return wrong("add", "%s", err)
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	raw, err := wire.JSON(def)
	if err != nil {
		return err
	}
	existed, err := s.edit(remote.Edit{Name: name, Definition: raw})
	if err != nil {
		return err
	}
	_ = s.say("%s %s (%s)%s", map[bool]string{true: "replaced", false: "added"}[existed], name, server.Type, s.on())
	if s.watched {
		s.introduce(b, name)
	}
	return nil
}

// introduce tells a person who added a server whether it works, and what agents will be told
// it is for.
func (s *shell) introduce(b registry.Backend, name string) {
	var rows []registry.Service
	err := s.during("Connecting to "+name+"…", func() (err error) {
		rows, err = b.List(s.ctx, registry.ListRequest{Server: name, Refresh: true})
		return err
	})
	switch {
	case err != nil || len(rows) == 0:
	case rows[0].Error != "":
		s.hint("It does not work yet: %s.", rows[0].Error)
	case rows[0].About == "":
		s.hint("It has %s. Tell agents what it is for with: tap describe %s \"…\"", tools(rows[0].Tools), name)
	default:
		s.hint("It has %s. Agents are told it is for: %s\nTo say it better: tap describe %s \"…\"", tools(rows[0].Tools), rows[0].About, name)
	}
}

// remove deletes a server, any sign-in saved for it, and the pins on its tools.
func (s *shell) remove(args []string) error {
	fs := flags("remove")
	local := fs.Bool("local", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) != 1 || args[0] == "" {
		return wrong("remove", "remove takes the name of one server")
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	existed, err := s.edit(remote.Edit{Name: args[0], Remove: true})
	if err != nil {
		return err
	}
	if !existed {
		return fmt.Errorf("there is no server named %q. Run \"tap list\" to see the ones there are", args[0])
	}
	return s.say("removed %s%s", args[0], s.on())
}

// maxAbout bounds a description: every session of every agent loads it.
const maxAbout = 160

// describe shows or replaces the few words that tell agents what a server is for.
func (s *shell) describe(args []string) error {
	fs := flags("describe")
	local := fs.Bool("local", false, "")
	clear := fs.Bool("clear", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) == 0 || *clear && len(args) > 1 {
		return wrong("describe", "describe takes a server's name and the text, or --clear")
	}
	name, text := args[0], strings.Join(strings.Fields(strings.Join(args[1:], " ")), " ")
	if len([]rune(text)) > maxAbout {
		return wrong("describe", "a description is at most %d characters: every agent loads it at every start", maxAbout)
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	if text != "" || *clear {
		if _, err := s.edit(remote.Edit{Name: name, About: &text}); err != nil {
			return err
		}
	}
	rows, err := b.List(s.ctx, registry.ListRequest{Server: name, Saved: true})
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].About == "" {
		return s.say("%s has no description yet; tap makes one when it has seen its tools", name)
	}
	return s.say("%s: %s", name, rows[0].About)
}

func tools(count int) string {
	if count == 1 {
		return "1 tool"
	}
	return fmt.Sprintf("%d tools", count)
}

// recent is how long a change in a tool's definition stays in the list.
const recent = 14 * 24 * time.Hour

// list shows every server, or one, with its tool count and purpose, or why it is unavailable.
// It asks the servers, so what it prints is how things are now; --cached prints what tap last
// saw without asking.
func (s *shell) list(args []string) error {
	fs := flags("list")
	asJSON := fs.Bool("json", false, "")
	local := fs.Bool("local", false, "")
	cached := fs.Bool("cached", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) > 1 {
		return wrong("list", "list takes the name of one server, or none; \"tap search %s\" looks for tools", strings.Join(args, " "))
	}
	b, err := s.open(*local, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	req := registry.ListRequest{Saved: *cached, Refresh: !*cached}
	if len(args) == 1 {
		req.Server = args[0]
	}
	var rows []registry.Service
	err = s.during("Asking the servers for their tools…", func() (err error) { rows, err = b.List(s.ctx, req); return err })
	if err != nil {
		return err
	}
	if *asJSON {
		return s.json(map[string]any{"servers": rows})
	}
	if len(rows) == 0 {
		s.hint("Run \"tap import\" to bring over the ones your agents have, or \"tap help add\" to add one.")
		return s.say("No servers yet%s.", s.on())
	}
	table, changes := [][]string{}, []string{}
	for _, row := range rows {
		if row.Error != "" {
			why := "unavailable: " + row.Error
			if row.Tools > 0 {
				why += " (" + tools(row.Tools) + " when last reached)"
			}
			table = append(table, []string{row.Server, why})
			continue
		}
		table = append(table, []string{row.Server, tools(row.Tools), row.About})
		if len(row.Changed) > 0 && time.Since(row.ChangedAt) < recent {
			changes = append(changes, fmt.Sprintf("%s changed the definition of %s on %s.", row.Server, strings.Join(row.Changed, ", "), row.ChangedAt.Local().Format("2006-01-02")))
		}
	}
	s.table(table)
	for _, change := range changes {
		_ = s.say("%s", change)
	}
	return nil
}

// adders are the agents tap can point at itself, each with the command its own tool takes to
// add an MCP server, in the order bare connect reports them.
var adders = []struct {
	id      string
	command []string
}{
	{"claude", []string{"claude", "mcp", "add", "--scope", "user", "tap", "--", "tap"}},
	{"codex", []string{"codex", "mcp", "add", "tap", "--", "tap"}},
	{"opencode", []string{"opencode", "mcp", "add", "--global", "tap", "--", "tap"}},
	{"copilot", []string{"copilot", "mcp", "add", "tap", "--", "tap"}},
	{"vscode", []string{"code", "--add-mcp", `{"name":"tap","type":"stdio","command":"tap"}`}},
}

// hasTap reports whether an agent's own config already holds tap.
func hasTap(id, home, cwd string) (bool, error) {
	for _, place := range agents.Places(home, cwd) {
		if _, err := os.Stat(place.Path); place.ID != id || !place.User || err != nil {
			continue
		}
		found, err := agents.Read(place, cwd)
		if err != nil {
			return false, err
		}
		for _, skipped := range found.Skipped {
			if skipped.Name == "tap" && strings.Contains(skipped.Why, "turned off") {
				return false, fmt.Errorf("tap is turned off in %s; enable it there before connecting", place.Path)
			}
		}
		if found.Has("tap") {
			return true, nil
		}
	}
	return false, nil
}

// connect points coding agents at tap by running each agent's own command: only that command
// writes the agent's config. With no argument it connects every agent it finds; the agents
// named are all settled before any command runs, so a mistake leaves every config as it was.
func (s *shell) connect(args []string) error {
	args, err := parse(flags("connect"), args)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	ids := []string{}
	for _, a := range adders {
		ids = append(ids, a.id)
	}
	for _, id := range args {
		if slices.Contains(ids, id) {
			continue
		}
		if meant := nearest(id, ids); meant != "" {
			return wrong("connect", "%q is not an agent tap can connect. Did you mean %q?", id, meant)
		}
		return wrong("connect", "%q is not an agent tap can connect. The agents are %s", id, strings.Join(ids, ", "))
	}
	todo, rows := map[string][]string{}, [][]string{}
	for _, a := range adders {
		named := slices.Contains(args, a.id)
		if len(args) > 0 && !named {
			continue
		}
		has, err := hasTap(a.id, home, cwd)
		if err != nil {
			return err
		}
		if !has {
			if _, err := exec.LookPath(a.command[0]); err != nil && named {
				return fmt.Errorf("no %s command was found on this machine, so tap cannot connect %s", a.command[0], a.id)
			} else if err != nil {
				continue
			}
			todo[a.id] = a.command
		}
		rows = append(rows, []string{a.id, "has tap already"})
	}
	if len(rows) == 0 {
		return fmt.Errorf("no coding agent was found on this machine. tap looked for %s", strings.Join(ids, ", "))
	}
	var failed error
	for i, row := range rows {
		command := todo[row[0]]
		if command == nil {
			continue
		}
		out, err := exec.Command(command[0], command[1:]...).CombinedOutput()
		text := strings.TrimSpace(string(out))
		switch {
		case err == nil:
			rows[i][1] = "connected"
		case strings.Contains(text, "already exists"):
			// The command refuses a second server under one name, which is what was asked for.
		default:
			if text == "" {
				text = err.Error()
			}
			rows[i][1] = "could not add tap: " + text
			failed = errors.New("not every agent was connected")
		}
	}
	s.table(rows)
	if len(todo) > 0 && failed == nil {
		s.hint("Start a new agent session so it loads tap.")
	}
	return failed
}

// core is what makes two definitions the same server, without the user's choices about it.
func core(s *config.Server) config.Server {
	return config.Server{Type: s.Type, URL: s.URL, Headers: s.Headers, BearerTokenEnv: s.BearerTokenEnv, Command: s.Command, Env: s.Env, Cwd: s.Cwd}
}

// imports adds the servers that coding agents already have. It reads the agents' files and
// changes only tap's.
func (s *shell) imports(args []string) error {
	fs := flags("import")
	var dry, force bool
	fs.BoolVar(&dry, "dry-run", false, "")
	fs.BoolVar(&dry, "n", false, "")
	fs.BoolVar(&force, "force", false, "")
	fs.BoolVar(&force, "f", false, "")
	asJSON := fs.Bool("json", false, "")
	local := fs.Bool("local", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	f, err := config.Load(s.path)
	if err != nil {
		return err
	}
	if f.Selected != "" && !*local {
		return errors.New("a remote is selected, and this machine's commands and paths would not work there. Run \"tap import --local\" to add them to this machine's servers")
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	places, err := sources(args, agents.Places(home, cwd))
	if err != nil {
		return err
	}
	type skip struct {
		Name string `json:"name"`
		Why  string `json:"why"`
	}
	type entry struct {
		Name       string      `json:"name"`
		Definition wire.Object `json:"definition"`
	}
	type source struct {
		Agent   string  `json:"agent"`
		Path    string  `json:"path"`
		Servers []entry `json:"servers"`
		Skipped []skip  `json:"skipped"`
	}
	report, added, literal := []source{}, 0, false
	have := map[string]*config.Server{}
	for i := range f.Servers {
		have[f.Servers[i].Name] = &f.Servers[i]
	}
	for _, place := range places {
		found, err := agents.Read(place, cwd)
		if err != nil {
			return err
		}
		if len(found.Servers)+len(found.Skipped) == 0 {
			continue
		}
		from, lines := source{found.Agent, found.Path, []entry{}, []skip{}}, []string{}
		leave := func(name, why, line string) {
			from.Skipped = append(from.Skipped, skip{name, why})
			lines = append(lines, line)
		}
		for _, server := range found.Servers {
			parsed, err := config.ParseServer(server.Name, server.Def)
			if err == nil {
				err = config.CheckName(server.Name)
			}
			old := have[server.Name]
			switch {
			case err != nil:
				leave(server.Name, err.Error(), "skipped "+server.Name+": "+err.Error())
				continue
			case old != nil && old.Problem == nil && reflect.DeepEqual(core(old), core(parsed)):
				leave(server.Name, "tap has it already", "has "+server.Name+" already")
				continue
			case old != nil && !force:
				leave(server.Name, "tap has another server by that name", "skipped "+server.Name+": tap has another server by that name; --force replaces it")
				continue
			}
			if !dry {
				if _, err = config.Put(s.path, server.Name, server.Def); err != nil {
					return err
				}
			}
			line := map[bool]string{true: "would add ", false: "added "}[dry] + server.Name + " (" + parsed.Type + ")"
			if server.Note != "" {
				line += ", " + server.Note
			}
			lines = append(lines, line)
			have[server.Name] = parsed
			from.Servers = append(from.Servers, entry{server.Name, server.Def})
			added++
			for _, values := range []map[string]string{parsed.Env, parsed.Headers} {
				for _, value := range values {
					literal = literal || value != "" && !strings.Contains(value, "${")
				}
			}
		}
		for _, skipped := range found.Skipped {
			leave(skipped.Name, skipped.Why, "skipped "+skipped.Name+": "+skipped.Why)
		}
		report = append(report, from)
		if !*asJSON {
			_ = s.say("From %s (%s)\n  %s", found.Agent, found.Path, strings.Join(lines, "\n  "))
		}
	}
	if *asJSON {
		return s.json(map[string]any{"dryRun": dry, "sources": report})
	}
	switch {
	case len(report) == 0:
		return s.say("No servers were found in the configs tap read.")
	case dry:
		s.hint("Nothing was changed. Run \"tap import\" to add them.")
	case added > 0:
		if literal {
			s.hint("Some values were copied as written, secrets included. To keep one out of tap's config, put it in an environment variable and write ${NAME} in its place.")
		}
		s.hint("Run \"tap list\" to check that they connect. Then take them out of each agent's config and leave tap there: your agent loads two tools from then on.")
	}
	return nil
}

// sources gives the files to import from: the ones named, by agent or path, or every one there is.
func sources(args []string, known []agents.Place) ([]agents.Place, error) {
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	places, ids := []agents.Place{}, []string{}
	for _, place := range known {
		if !slices.Contains(ids, place.ID) {
			ids = append(ids, place.ID)
		}
		if len(args) == 0 && exists(place.Path) {
			places = append(places, place)
		}
	}
	if len(args) == 0 && len(places) == 0 {
		looked := ""
		for _, place := range known {
			looked += "\n  " + place.Path
		}
		return nil, fmt.Errorf("no agent's config was found. tap looked for:%s\nPass the path of a config file to read another", looked)
	}
	for _, arg := range args {
		before := len(places)
		for _, place := range known {
			if place.ID == arg && exists(place.Path) {
				places = append(places, place)
			}
		}
		switch meant := nearest(arg, ids); {
		case len(places) > before:
		case exists(arg):
			places = append(places, agents.Place{ID: "file", Agent: filepath.Base(arg), Path: arg})
		case slices.Contains(ids, arg):
			return nil, fmt.Errorf("no config for %s was found on this machine", arg)
		case meant != "":
			return nil, wrong("import", "%q is not an agent tap knows or a file. Did you mean %s?", arg, meant)
		default:
			return nil, wrong("import", "%q is not an agent tap knows or a file. The agents are %s", arg, strings.Join(ids, ", "))
		}
	}
	return places, nil
}
