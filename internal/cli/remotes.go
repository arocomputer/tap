package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/config"
	"github.com/arocomputer/tap/v2/internal/remote"
	"golang.org/x/term"
)

func browser(page string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	path, err := exec.LookPath(opener)
	if err != nil {
		return err
	}
	return exec.Command(path, page).Start()
}

// auth signs in to a server that uses OAuth, or forgets its sign-in.
func (s *shell) auth(args []string) error {
	fs := flags("auth")
	client := fs.String("client-id", "", "")
	secretFile := fs.String("client-secret-file", "", "")
	var port int
	fs.IntVar(&port, "port", 0, "")
	fs.IntVar(&port, "p", 0, "")
	quiet := fs.Bool("no-browser", false, "")
	forget := fs.Bool("remove", false, "")
	local := fs.Bool("local", false, "")
	args, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(args) != 1 || args[0] == "" {
		return wrong("auth", "auth takes the name of one server")
	}
	if port < 0 || port > 65535 {
		return wrong("auth", "--port takes a port from 1 to 65535")
	}
	name, secret := args[0], ""
	if *secretFile != "" {
		var b []byte
		if *secretFile == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(*secretFile)
		}
		if err != nil {
			return fmt.Errorf("cannot read the client secret from %s", *secretFile)
		}
		secret = strings.TrimSpace(string(b))
	}
	if !*local {
		if s.remote, err = remote.Open(s.path); err != nil {
			return err
		}
	}
	open := browser
	if *quiet {
		open = nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
	defer cancel()
	var result *auth.Result
	switch {
	case *forget:
		had := false
		if s.remote != nil {
			had, err = s.remote.SignOut(ctx, name)
		} else if _, err = remote.SignInOptions(s.path, name, s.version); err == nil {
			had, err = auth.Remove(s.path, name)
		}
		if err != nil {
			return err
		}
		return s.say("%s%s", map[bool]string{true: "signed out of " + name, false: name + " had no sign-in"}[had], s.on())
	case s.remote != nil:
		result, err = s.remote.SignIn(ctx, name, *client, secret, port, open, s.errOut)
	default:
		var o auth.Options
		if o, err = remote.SignInOptions(s.path, name, s.version); err != nil {
			return err
		}
		o.ClientID, o.ClientSecret, o.Port, o.Say, o.Open = *client, secret, port, s.errOut, open
		result, err = auth.Authorize(ctx, o)
	}
	if err != nil {
		return err
	}
	switch {
	case result.SignedIn:
		s.hint("Agents that are already running find its tools on their next search.")
		return s.say("signed in to %s (%s)%s", name, tools(result.Tools), s.on())
	case result.HadGrant:
		s.hint("To sign in as someone else, run \"tap auth %s --remove\" first.", name)
		return s.say("%s is signed in already (%s)%s", name, tools(result.Tools), s.on())
	}
	return s.say("%s did not ask for a sign-in (%s)%s", name, tools(result.Tools), s.on())
}

// remotes shares this machine's servers, or chooses the machine whose servers to use.
func (s *shell) remotes(args []string) error {
	names := []string{"serve", "pair", "use", "off", "status", "list", "remove", "devices", "revoke"}
	if len(args) == 0 {
		return wrong("remote", "remote needs one of %s", strings.Join(names, ", "))
	}
	command := args[0]
	fs := flags("remote")
	addr := fs.String("addr", "", "")
	cert := fs.String("tls-cert", "", "")
	key := fs.String("tls-key", "", "")
	role := fs.String("role", remote.Execution, "")
	args, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	takes := map[string]struct {
		count int
		what  string
	}{"pair": {2, "a name for the remote and its https address"}, "use": {1, "the name of a paired remote"}, "remove": {1, "the name of a paired remote"}, "revoke": {1, "the id of a device, as \"tap remote devices\" prints it"}}
	if want := takes[command]; slices.Contains(names, command) && len(args) != want.count {
		if want.what == "" {
			want.what = "no arguments"
		}
		return wrong("remote", "remote %s takes %s", command, want.what)
	}
	f, err := config.Load(s.path)
	if err != nil && command != "off" && command != "pair" {
		return err
	}
	switch command {
	case "serve":
		if (*cert == "") != (*key == "") {
			return wrong("remote", "--tls-cert and --tls-key go together")
		}
		return remote.Serve(s.ctx, s.path, s.version, remote.HostOptions{Addr: *addr, CertFile: *cert, KeyFile: *key}, s.errOut)
	case "pair":
		return s.pair(args[0], args[1], *role)
	case "use":
		if err := config.SelectRemote(s.path, args[0]); err != nil {
			if _, ok := f.Remotes[args[0]]; !ok {
				return fmt.Errorf("there is no remote named %q. Pair with it first: tap remote pair %s https://HOST:PORT", args[0], args[0])
			}
			return err
		}
		return s.say("using the remote %s (%s)", args[0], f.Remotes[args[0]].URL)
	case "off":
		if err := config.SelectRemote(s.path, ""); err != nil {
			return err
		}
		return s.say("using this machine's own servers")
	case "status":
		c, err := remote.Open(s.path)
		if err != nil {
			return err
		}
		if c == nil {
			return s.say("using this machine's own servers")
		}
		defer c.Close()
		if err := s.during("Asking the remote…", func() error { return c.Check(s.ctx) }); err != nil {
			return err
		}
		return s.say("using the remote %s (%s), which answers", c.Name, f.Remotes[c.Name].URL)
	case "list":
		if len(f.Remotes) == 0 {
			return s.say("No remotes are paired.")
		}
		rows := [][]string{}
		for _, name := range slices.Sorted(maps.Keys(f.Remotes)) {
			rows = append(rows, []string{map[bool]string{true: "*", false: " "}[name == f.Selected], name, f.Remotes[name].URL})
		}
		s.table(rows)
		return nil
	case "remove":
		removed, err := config.RemoveRemote(s.path, args[0])
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("there is no remote named %q", args[0])
		}
		return s.say("removed the remote %s", args[0])
	case "devices":
		devices, err := remote.Devices(s.path)
		if err != nil {
			return err
		}
		if len(devices) == 0 {
			return s.say("No devices are paired with this machine.")
		}
		rows := [][]string{}
		for _, d := range devices {
			rows = append(rows, []string{d.ID, d.Name, d.Role, "since " + d.AddedAt.Local().Format("2006-01-02")})
		}
		s.table(rows)
		return nil
	case "revoke":
		revoked, err := remote.Revoke(s.path, args[0])
		if err != nil {
			return err
		}
		if !revoked {
			return fmt.Errorf("there is no device %q. Run \"tap remote devices\" to see them", args[0])
		}
		return s.say("revoked %s; its next request is refused", args[0])
	}
	if meant := nearest(command, names); meant != "" {
		return wrong("remote", "remote has no %q. Did you mean %q?", command, meant)
	}
	return wrong("remote", "remote has no %q; it has %s", command, strings.Join(names, ", "))
}

// pair trusts another machine: the person compares its certificate, then types its code.
func (s *shell) pair(name, address, role string) error {
	if role != remote.Execution && role != remote.Admin {
		return wrong("remote", "--role takes execution or admin")
	}
	base, err := config.RemoteURL(address)
	if err != nil {
		return wrong("remote", "%s", err)
	}
	if err := config.CheckName(name); err != nil {
		return wrong("remote", "a remote's name is letters, digits, dashes and underscores")
	}
	if !terminal(os.Stdin) {
		return errors.New("pairing needs a person at a terminal, to compare the certificate and type the code")
	}
	seen, err := remote.Inspect(s.ctx, base)
	if err != nil {
		return err
	}
	fmt.Fprintf(s.errOut, "%s is %q, with the certificate fingerprint\n\n  %s\n\nIt must be the one \"tap remote serve\" shows there. Is it? [y/N] ", base, seen.Name, seen.Fingerprint)
	var answer string
	_, _ = fmt.Fscanln(os.Stdin, &answer)
	if answer = strings.ToLower(answer); answer != "y" && answer != "yes" {
		return errors.New("not paired")
	}
	fmt.Fprintf(s.errOut, "The %s code shown there: ", role)
	code, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(s.errOut)
	if err != nil {
		return errors.New("cannot read the code")
	}
	device, err := os.Hostname()
	if err != nil {
		device = "a device"
	}
	if err = remote.Pair(s.ctx, s.path, name, base, seen.Fingerprint, strings.TrimSpace(string(code)), device, role); err != nil {
		return err
	}
	s.hint("Agents use its servers from their next session. \"tap remote off\" goes back to this machine's own.")
	return s.say("paired with %s and using it (%s)", name, role)
}
