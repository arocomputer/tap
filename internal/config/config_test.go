package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/arocomputer/tap/v2/internal/wire"
)

func write(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "servers.json")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestConcurrentEdits pins that edits made at once all survive, with what they do not touch.
func TestConcurrentEdits(t *testing.T) {
	path := write(t, `{"note":"mine","servers":{},"settings":{"deadlineMs":7}}`)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := Put(path, fmt.Sprint("s", i), wire.Object{{Name: "url", Value: "https://example.com"}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f, err := Load(path)
	raw, _ := os.ReadFile(path)
	if err != nil || len(f.Servers) != 20 || f.Settings.DeadlineMs != 7 || !strings.Contains(string(raw), `"note": "mine"`) {
		t.Fatalf("%d servers, %v: %s", len(f.Servers), err, raw)
	}
}

// TestMalformedConfigIsLeftAlone pins that tap neither uses nor edits a config it cannot read.
func TestMalformedConfigIsLeftAlone(t *testing.T) {
	for _, text := range []string{`[]`, `{"servers":null}`, `{"settings":{"deadlineMs":"5"}}`, `{"settings":{"typo":1}}`, `{"pins":"x"}`, `{"selectedRemote":"gone"}`, `{"remote":{"url":"https://example.com","tokenEnv":"T"}}`} {
		path := write(t, text)
		if _, err := Load(path); err == nil {
			t.Errorf("%s was accepted", text)
		}
		if _, err := Put(path, "x", wire.Object{{Name: "url", Value: "https://example.com"}}); err == nil {
			t.Errorf("%s was edited", text)
		}
		if raw, _ := os.ReadFile(path); string(raw) != text {
			t.Errorf("%s became %s", text, raw)
		}
	}
}

// TestRemotes pins a remote's life in the config, and that its token stays out of it.
func TestRemotes(t *testing.T) {
	path := write(t, `{"servers":{},"remote":{"url":"https://old.example","tokenEnv":"T"}}`)
	r := Remote{URL: "https://home.example:8443", Device: "d1", Fingerprint: strings.Repeat("ab", 32)}
	if err := PutRemote(path, "home", r, "the-token"); err != nil {
		t.Fatal(err)
	}
	f, err := Load(path)
	if err != nil || f.Selected != "home" || f.Remotes["home"] != r {
		t.Fatalf("%+v, %v", f, err)
	}
	if token, err := RemoteToken(path, r); err != nil || token != "the-token" {
		t.Fatal(token, err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "the-token") {
		t.Fatal("the token is in the config")
	}
	if removed, err := RemoveRemote(path, "home"); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if _, err := RemoteToken(path, r); err == nil {
		t.Fatal("the token outlived the remote")
	}
	for _, bad := range []string{"http://example.com", "https://u:p@example.com", "https://example.com/other", "https://example.com?q=1", "example.com"} {
		if _, err := RemoteURL(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
