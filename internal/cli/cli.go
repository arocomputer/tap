// Package cli is tap's command line. Run bare by an agent, tap serves MCP; every other
// invocation is a command for a person, over the same servers.
//
// Output a person asked for goes to stdout; what tap says about it goes to stderr. Exit codes
// are 0 for success, 1 for a command that failed, and 2 for a command that was called wrongly.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/daemon"
	"github.com/arocomputer/tap/v2/internal/human"
	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/arocomputer/tap/v2/internal/remote"
	"github.com/arocomputer/tap/v2/internal/server"
	"github.com/arocomputer/tap/v2/internal/wire"
	"golang.org/x/term"
)

// misuse is a mistake in how a command was called. It is reported with the command's usage
// and exits 2.
type misuse struct{ command, message string }

func (m *misuse) Error() string { return m.message }

func wrong(command, format string, args ...any) error {
	return &misuse{command, fmt.Sprintf(format, args...)}
}

type shell struct {
	ctx           context.Context
	path, version string
	out, errOut   io.Writer
	// rawErr is errOut without escaping, for tap's own cursor controls, which must reach a
	// terminal unmodified.
	rawErr io.Writer
	// watched is true when stderr is a terminal: hints and progress are for a person, and are
	// left out of logs and pipes.
	watched bool
	// plain holds the arguments after --, which are never flags, and split whether there was one.
	plain []string
	split bool
	// remote is the remote the command works on, or nil for this machine. open sets it.
	remote *remote.Client
}

func terminal(w any) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Run executes a command and returns its process exit code.
func Run(ctx context.Context, args []string, version string, stdout, stderr io.Writer) int {
	s := &shell{ctx: ctx, path: config.Path(), version: version, out: human.Writer{W: stdout}, errOut: human.Writer{W: stderr}, rawErr: stderr, watched: terminal(stderr)}
	err := s.run(args)
	if err == nil {
		return 0
	}
	message := registry.Message(err)
	var f *registry.Failure
	if errors.As(err, &f) && f.Recovery != "" {
		message += ". " + f.Recovery
	}
	fmt.Fprintln(s.errOut, "tap: "+message)
	var m *misuse
	if !errors.As(err, &m) {
		return 1
	}
	if t := find(m.command); t != nil {
		fmt.Fprintln(s.errOut)
		for i, line := range t.usage {
			fmt.Fprintln(s.errOut, map[bool]string{true: "Usage: ", false: "       "}[i == 0]+line)
		}
		fmt.Fprintf(s.errOut, "Run \"tap help %s\" for examples.\n", m.command)
	} else {
		fmt.Fprintln(s.errOut, "Run \"tap help\" for the commands.")
	}
	return 2
}

// commands are what a person can type. A command gets its arguments up to --.
var commands = map[string]func(*shell, []string) error{
	"add": (*shell).add, "remove": (*shell).remove, "list": (*shell).list, "describe": (*shell).describe,
	"connect": (*shell).connect, "import": (*shell).imports, "auth": (*shell).auth,
	"search": (*shell).search, "inspect": (*shell).inspect, "call": (*shell).call, "pin": (*shell).pin, "unpin": (*shell).unpin,
	"remote": (*shell).remotes, "daemon": (*shell).daemon, "config": (*shell).config, "path": (*shell).where,
}

func (s *shell) run(args []string) error {
	// Arguments after -- belong to a server's command, so help and flags are looked for before it.
	for i, arg := range args {
		if arg == "--" {
			args, s.plain, s.split = args[:i], args[i+1:], true
			break
		}
	}
	if len(args) == 0 && s.split {
		return wrong("", "a command comes before --")
	}
	if len(args) == 0 {
		// A person who runs tap bare gets help; an agent, whose end is a pipe, gets the server.
		if terminal(os.Stdin) {
			brief(s.out, s.version)
			return nil
		}
		return s.serve()
	}
	command, rest := args[0], args[1:]
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" {
			command, rest = "help", []string{command}
			break
		}
	}
	switch command {
	case "help", "-h", "--help":
		if len(rest) == 0 {
			full(s.out, s.version)
			return nil
		}
		t := find(rest[0])
		if t == nil {
			return s.unknown(rest[0])
		}
		explain(s.out, t)
		return nil
	case "version", "--version", "-v":
		fmt.Fprintln(s.out, s.version)
		return nil
	}
	if do := commands[command]; do != nil {
		return do(s, rest)
	}
	return s.unknown(command)
}

// serve is tap as an agent runs it.
func (s *shell) serve() error {
	f, err := config.Load(s.path)
	if err != nil {
		return err
	}
	b, err := s.open(false, s.errOut)
	if err != nil {
		return err
	}
	defer b.Close()
	return server.Serve(s.ctx, b, s.version, f.Pins, s.errOut)
}

// open gives the servers a command works on: the selected remote's, or this machine's when
// none is selected or local is asked for. The caller closes it. What servers print to their
// standard error goes to stderr when they run in this process.
func (s *shell) open(local bool, stderr io.Writer) (registry.Backend, error) {
	f, err := config.Load(s.path)
	if err != nil {
		return nil, err
	}
	if f.Selected != "" && !local {
		if s.remote, err = remote.Open(s.path); err != nil {
			return nil, err
		}
		s.hint("Using the remote %s.", s.remote.Name)
		return s.remote, nil
	}
	if !f.Settings.Daemon {
		return registry.Local(s.path, s.version, stderr), nil
	}
	b, why := daemon.Open(s.ctx, s.path, s.version, stderr)
	if why != nil {
		fmt.Fprintf(s.errOut, "tap: not sharing servers with other agents: %v\n", why)
	}
	return b, nil
}

// on names the remote a change was made on, for the line that reports it.
func (s *shell) on() string {
	if s.remote == nil {
		return ""
	}
	return " on " + s.remote.Name
}

func (s *shell) hint(format string, args ...any) {
	if s.watched {
		fmt.Fprintf(s.errOut, format+"\n", args...)
	}
}

// during shows a watching person that tap is waiting for something, once work has run long
// enough to look stuck, and clears the line when the work is done.
func (s *shell) during(message string, work func() error) error {
	if !s.watched {
		return work()
	}
	shown := make(chan bool, 1)
	timer := time.AfterFunc(200*time.Millisecond, func() { fmt.Fprint(s.errOut, message); shown <- true })
	err := work()
	if !timer.Stop() {
		<-shown
		fmt.Fprint(s.rawErr, "\r\033[K")
	}
	return err
}

type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

func flags(command string) *flag.FlagSet { return flag.NewFlagSet(command, flag.ContinueOnError) }

// parse reads a command's flags wherever they stand among its arguments and returns the
// arguments. It turns the flag package's errors into ones that say what to type instead.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	command := fs.Name()
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	positional := []string{}
	for {
		if err := fs.Parse(args); err != nil {
			text := err.Error()
			if name, ok := strings.CutPrefix(text, "flag provided but not defined: -"); ok {
				name = "--" + strings.TrimLeft(name, "-")
				known := []string{}
				fs.VisitAll(func(f *flag.Flag) {
					if len(f.Name) > 1 {
						known = append(known, "--"+f.Name)
					}
				})
				if meant := nearest(name, known); meant != "" {
					return nil, wrong(command, "%s has no flag %s. Did you mean %s?", command, name, meant)
				}
				return nil, wrong(command, "%s has no flag %s", command, name)
			}
			if name, ok := strings.CutPrefix(text, "flag needs an argument: -"); ok {
				return nil, wrong(command, "--%s needs a value", strings.TrimLeft(name, "-"))
			}
			return nil, wrong(command, "%s", strings.Replace(text, " -", " --", 1))
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional, args = append(positional, args[0]), args[1:]
	}
}

// json prints a value for scripts, its text exactly as it is.
func (s *shell) json(value any) error {
	b, err := wire.Pretty(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(human.Raw(s.out), string(b))
	return err
}

func (s *shell) say(format string, args ...any) error {
	_, err := fmt.Fprintf(s.out, format+"\n", args...)
	return err
}

// table prints rows with their columns aligned. A row's last cell is as long as it is.
func (s *shell) table(rows [][]string) {
	widths := []int{}
	for _, row := range rows {
		for i, cell := range row[:len(row)-1] {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], len([]rune(cell)))
		}
	}
	for _, row := range rows {
		last := len(row) - 1
		line := ""
		for i, cell := range row[:last] {
			line += cell + strings.Repeat(" ", widths[i]-len([]rune(cell))+2)
		}
		fmt.Fprintln(s.out, strings.TrimRight(line+row[last], " "))
	}
}

// unknown names a command tap does not have and, when it can, the one that was meant.
func (s *shell) unknown(command string) error {
	switch command {
	case "serve", "server", "mcp", "start", "run":
		return wrong("", "there is no %q command. Run with no command, tap serves MCP: that is how an agent starts it", command)
	case "refresh":
		return wrong("", "there is no \"refresh\" command. \"tap list\" asks every server again, and \"tap list NAME\" one")
	}
	names := []string{}
	for _, t := range topics {
		names = append(names, t.name)
	}
	if meant := nearest(command, names); meant != "" {
		return wrong("", "there is no %q command. Did you mean %q?", command, meant)
	}
	return wrong("", "there is no %q command", command)
}

func (s *shell) where(args []string) error {
	if len(args) > 0 {
		return wrong("path", "path takes no arguments")
	}
	return s.say("%s", s.path)
}

// config shows tap's settings, or one of them, and changes them: set keeps a value, unset goes
// back to the default. Settings are this machine's, whichever remote is selected.
func (s *shell) config(args []string) error {
	fs := flags("config")
	asJSON := fs.Bool("json", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	setting := func(name string) (config.Setting, error) {
		if found, ok := config.Find(name); ok {
			return found, nil
		}
		names := []string{}
		for _, known := range config.List {
			names = append(names, known.Name)
		}
		if meant := nearest(name, names); meant != "" {
			return config.Setting{}, wrong("config", "there is no setting %q. Did you mean %q?", name, meant)
		}
		return config.Setting{}, wrong("config", "there is no setting %q. Run \"tap config\" to see them", name)
	}
	show := func(name string) (string, error) {
		values, err := config.Values(s.path)
		for _, v := range values {
			if v.Name == name {
				return v.Text, nil
			}
		}
		return "", err
	}
	switch {
	case len(args) == 0:
		values, err := config.Values(s.path)
		if err != nil {
			return err
		}
		all, rows := wire.Object{}, [][]string{}
		for _, v := range values {
			kept, _ := v.Parse(v.Text)
			all.Set(v.Name, wire.Object{{Name: "value", Value: kept}, {Name: "from", Value: v.From}})
			rows = append(rows, []string{v.Name, v.Text, v.From, v.About})
		}
		if *asJSON {
			return s.json(all)
		}
		s.table(rows)
		return nil
	case args[0] == "set" && len(args) == 3, args[0] == "unset" && len(args) == 2:
		found, err := setting(args[1])
		if err != nil {
			return err
		}
		var kept any
		if args[0] == "set" {
			if kept, err = found.Parse(args[2]); err != nil {
				return wrong("config", "%s takes %s", found.Name, err)
			}
		}
		if err = config.Set(s.path, found.Name, kept); err != nil {
			return err
		}
		text, err := show(found.Name)
		if err != nil {
			return err
		}
		if found.Env != "" && os.Getenv(found.Env) != "" {
			s.hint("%s is set in this shell and wins over the config here.", found.Env)
		}
		return s.say("%s is now %s", found.Name, text)
	case args[0] == "set":
		return wrong("config", "set takes a setting's name and its value")
	case args[0] == "unset":
		return wrong("config", "unset takes a setting's name")
	case len(args) == 1:
		found, err := setting(args[0])
		if err != nil {
			return err
		}
		text, err := show(found.Name)
		if err != nil {
			return err
		}
		return s.say("%s", text)
	}
	return wrong("config", "config takes set or unset, not %q", args[0])
}

// daemon shows or stops the background process that agents share. run is that process; tap
// starts it by itself.
func (s *shell) daemon(args []string) error {
	fs := flags("daemon")
	asJSON := fs.Bool("json", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return wrong("daemon", "daemon takes status or stop")
	}
	switch args[0] {
	case "run":
		return daemon.Run(s.ctx, s.path, s.version, nil)
	case "stop":
		n, err := daemon.Stop(s.ctx, s.path, s.version)
		if err != nil {
			return err
		}
		if n == 0 {
			return s.say("the daemon is not running")
		}
		return s.say("stopped the daemon")
	case "status":
		info, err := daemon.Status(s.ctx, s.path, s.version)
		if err != nil {
			return err
		}
		if *asJSON {
			return s.json(info)
		}
		if info == nil {
			return s.say("the daemon is not running; the next agent starts it")
		}
		s.table([][]string{{"running since", info.Started.Local().Format("2006-01-02 15:04")}, {"process", fmt.Sprint(info.PID)}, {"version", info.Version},
			{"sessions", fmt.Sprint(info.Sessions)}, {"servers up", strings.Join(info.Servers, ", ")}, {"log", info.Log}})
		return nil
	}
	return wrong("daemon", "daemon takes status or stop, not %q", args[0])
}
