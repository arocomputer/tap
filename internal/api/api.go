// Package api carries registry.Backend over HTTP: from an agent's tap to the daemon, through a
// socket only its user can open, and to a paired machine, over TLS. A session is one request
// that stays open for as long as the agent does, so whatever ends the agent also ends the
// session and stops the servers it had to itself.
package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/arocomputer/tap/v2/internal/auth"
	"github.com/arocomputer/tap/v2/internal/registry"
	"github.com/arocomputer/tap/v2/internal/wire"
)

const sessionHeader = "Tap-Session"

// maxHosted bounds the sessions other machines may have open at once.
const maxHosted = 64

// Options say who a handler answers.
type Options struct {
	// Hosted is for other machines. Their sessions use this machine's directory and
	// environment, and are not told why a server fails, which can name files and commands here.
	Hosted bool
	// Opened and Closed are called around every session.
	Opened, Closed func()
}

type host struct {
	Options
	engine   *registry.Engine
	mu       sync.Mutex
	sessions map[string]*registry.Session
}

// answer is the body of every reply: a result or a failure.
type answer struct {
	Result any               `json:"result,omitempty"`
	Error  *registry.Failure `json:"error,omitempty"`
}

// Handler serves the engine under /v1/. It checks no credentials; what stands in front of it does.
func Handler(e *registry.Engine, o Options) http.Handler {
	h := &host{Options: o, engine: e, sessions: map[string]*registry.Session{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/session", h.open)
	mux.HandleFunc("POST /v1/list", serve(h, (*registry.Session).List))
	mux.HandleFunc("POST /v1/search", serve(h, (*registry.Session).Search))
	mux.HandleFunc("POST /v1/call", serve(h, (*registry.Session).Call))
	return mux
}

// open starts a session, tells its id, and ends it when the client goes away.
func (h *host) open(w http.ResponseWriter, r *http.Request) {
	var caller registry.Caller
	if !Read(w, r, &caller) {
		return
	}
	if h.Hosted {
		caller = registry.Here()
	}
	id := rand.Text()
	h.mu.Lock()
	if h.Hosted && len(h.sessions) >= maxHosted {
		h.mu.Unlock()
		http.Error(w, "too many sessions", http.StatusTooManyRequests)
		return
	}
	s := h.engine.Open(caller)
	h.sessions[id] = s
	h.mu.Unlock()
	if h.Opened != nil {
		h.Opened()
	}
	defer func() {
		h.mu.Lock()
		delete(h.sessions, id)
		h.mu.Unlock()
		s.Close()
		if h.Closed != nil {
			h.Closed()
		}
	}()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"session": id})
	if http.NewResponseController(w).Flush() == nil {
		<-r.Context().Done()
	}
}

// serve answers one kind of request for the session it names. An unknown session is gone, and
// the client opens another.
func serve[Q, R any](h *host, run func(*registry.Session, context.Context, Q) (R, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		s := h.sessions[r.Header.Get(sessionHeader)]
		h.mu.Unlock()
		if s == nil {
			http.Error(w, "no such session", http.StatusGone)
			return
		}
		var request Q
		if !Read(w, r, &request) {
			return
		}
		result, err := run(s, r.Context(), request)
		out := answer{Result: result}
		if err != nil {
			out = answer{Error: h.failure(err)}
		} else if h.Hosted {
			hide(result)
		}
		Write(w, out)
	}
}

func (h *host) failure(err error) *registry.Failure {
	var f *registry.Failure
	if !errors.As(err, &f) {
		if h.Hosted {
			return &registry.Failure{Code: "error", Message: "the remote's tap cannot answer; its config may be broken"}
		}
		return &registry.Failure{Code: "error", Message: registry.Message(err)}
	}
	if name, why, ok := strings.Cut(f.Message, ": "); ok && h.Hosted && f.Code == "server_unavailable" {
		return &registry.Failure{Code: f.Code, Message: name + ": " + public(why), Recovery: f.Recovery}
	}
	return f
}

// hide replaces the reasons servers fail with ones fit for another machine.
func hide(result any) {
	switch r := result.(type) {
	case []registry.Service:
		for i := range r {
			r[i].Error = public(r[i].Error)
		}
	case *registry.SearchResult:
		for i := range r.Unavailable {
			r.Unavailable[i].Error = public(r.Unavailable[i].Error)
		}
	}
}

// public keeps the one reason a person can act on from anywhere: a missing sign-in.
func public(why string) string {
	if why == "" || auth.IsRequiredMessage(why) {
		return why
	}
	return `it is not working there; run "tap list" on that machine to see why`
}

// Read decodes a JSON request body, which must arrive promptly, or answers with the refusal.
func Read(w http.ResponseWriter, r *http.Request, to any) bool {
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Now().Add(30 * time.Second))
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, wire.MaxMessageBytes)).Decode(to)
	_ = control.SetReadDeadline(time.Time{})
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

// Write sends a JSON reply.
func Write(w http.ResponseWriter, value any) {
	b, err := wire.JSON(value)
	if err != nil {
		http.Error(w, fmt.Sprintf("cannot encode the reply: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}
