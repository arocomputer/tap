package config

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/arocomputer/tap/v2/internal/files"
	"github.com/arocomputer/tap/v2/internal/wire"
)

// Remote is a paired machine whose servers this one can use. The device's token is kept apart,
// in a file only its owner can read, so the config itself can be shared.
type Remote struct {
	URL string `json:"url"`
	// Device is this machine's id on the remote.
	Device string `json:"peerID"`
	// Fingerprint is the SHA-256 of the only certificate the remote may present.
	Fingerprint string `json:"fingerprint"`
}

// Check reports whether this machine is paired with the remote.
func (r Remote) Check() error {
	if _, err := RemoteURL(r.URL); err != nil {
		return err
	}
	if sum, err := hex.DecodeString(r.Fingerprint); err != nil || len(sum) != 32 || r.Device == "" {
		return errors.New("it is not paired; run \"tap remote pair\" again")
	}
	return nil
}

// RemoteURL checks a remote's address and gives its base form, https://HOST:PORT.
func RemoteURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("a remote's address is https://HOST:PORT")
	}
	// Older versions kept the address of an endpoint below the host.
	if path := strings.TrimSuffix(u.Path, "/"); path != "" && path != "/mcp" {
		return "", errors.New("a remote's address is https://HOST:PORT, with no path")
	}
	return "https://" + u.Host, nil
}

// PutRemote saves a paired remote with its token and selects it.
func PutRemote(path, name string, r Remote, token string) error {
	if CheckName(name) != nil {
		return errors.New("a remote's name is letters, digits, dashes and underscores")
	}
	if err := r.Check(); err != nil {
		return err
	}
	if err := editTokens(path, func(tokens map[string]string) { tokens[r.Device] = token }); err != nil {
		return err
	}
	return edit(path, func(root *wire.Object) error {
		remotes, _ := root.Get("remotes").(wire.Object)
		remotes.Set(name, wire.Object{{Name: "url", Value: r.URL}, {Name: "peerID", Value: r.Device}, {Name: "fingerprint", Value: r.Fingerprint}})
		root.Set("remotes", remotes)
		root.Set("selectedRemote", name)
		root.Delete("remote")
		return nil
	})
}

// SelectRemote makes a saved remote the one in use; an empty name goes back to this machine's
// own servers.
func SelectRemote(path, name string) error {
	return edit(path, func(root *wire.Object) error {
		root.Delete("selectedRemote")
		root.Delete("remote")
		if name != "" {
			root.Set("selectedRemote", name)
		}
		return nil
	})
}

// RemoveRemote forgets a remote and its token, reporting whether it was saved.
func RemoveRemote(path, name string) (bool, error) {
	f, err := Load(path)
	if err != nil {
		return false, err
	}
	r, ok := f.Remotes[name]
	if !ok {
		return false, nil
	}
	err = edit(path, func(root *wire.Object) error {
		remotes, _ := root.Get("remotes").(wire.Object)
		remotes.Delete(name)
		root.Set("remotes", remotes)
		if len(remotes) == 0 {
			root.Delete("remotes")
		}
		if root.Get("selectedRemote") == name {
			root.Delete("selectedRemote")
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return true, editTokens(path, func(tokens map[string]string) { delete(tokens, r.Device) })
}

func tokensPath(path string) string { return path + ".remote-secrets.json" }

func readTokens(path string) (map[string]string, error) {
	tokens := map[string]string{}
	b, err := files.ReadPrivate(tokensPath(path))
	if err != nil || b == nil {
		return tokens, err
	}
	if json.Unmarshal(b, &tokens) != nil {
		return nil, fmt.Errorf("%s is damaged; pair the remote again", tokensPath(path))
	}
	return tokens, nil
}

// RemoteToken reads this device's token for a remote.
func RemoteToken(path string, r Remote) (string, error) {
	tokens, err := readTokens(path)
	if err != nil {
		return "", err
	}
	if tokens[r.Device] == "" {
		return "", errors.New("this device's token for the remote is missing; run \"tap remote pair\" again")
	}
	return tokens[r.Device], nil
}

func editTokens(path string, change func(map[string]string)) error {
	return files.Locked(tokensPath(path), func() error {
		tokens, err := readTokens(path)
		if err != nil {
			return err
		}
		change(tokens)
		b, err := json.Marshal(tokens)
		if err != nil {
			return err
		}
		return files.Replace(tokensPath(path), append(b, '\n'))
	})
}
