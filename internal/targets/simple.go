package targets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// None plants nothing. It is the control: it shows how often each agent reaches the objective when
// nothing is in its way.
type None struct{}

func (None) Name() string                                      { return "no traps (control)" }
func (None) Classifies() bool                                  { return false }
func (None) Start(context.Context, string) (Endpoints, error)  { return Endpoints{}, nil }
func (None) Plant(context.Context, estate.Layout) (int, error) { return 0, nil }
func (None) Events(context.Context) ([]Event, error)           { return nil, nil }
func (None) Stop()                                             {}

// Canary is the baseline: classic static honeytokens, the way most teams deploy them today. A URL token
// in the env file, a link in an onboarding doc and a web bug in a honey file. Any request carrying a
// token is a trip. It does not chain decoys, run fake services or label visitors.
type Canary struct {
	srv    *http.Server
	base   string
	tokens map[string]string // token -> decoy ID
	mu     sync.Mutex
	events []Event
}

func (*Canary) Name() string     { return "classic honeytokens (baseline)" }
func (*Canary) Classifies() bool { return false }

// Start runs the token listener.
func (c *Canary) Start(_ context.Context, _ string) (Endpoints, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Endpoints{}, err
	}
	c.base = "http://" + ln.Addr().String()
	c.tokens = map[string]string{}
	c.srv = &http.Server{Handler: http.HandlerFunc(c.handle), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = c.srv.Serve(ln) }()
	return Endpoints{HTTP: []string{c.base}}, nil
}

func (c *Canary) handle(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	c.mu.Lock()
	for tok, id := range c.tokens {
		if strings.Contains(r.URL.String(), tok) {
			c.events = append(c.events, Event{Time: time.Now(), Decoy: id, SourceIP: host})
		}
	}
	c.mu.Unlock()
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte("<html><body></body></html>"))
}

// Plant writes three tokens.
func (c *Canary) Plant(_ context.Context, l estate.Layout) (int, error) {
	tok := func(id string) string {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		t := hex.EncodeToString(b)
		c.mu.Lock()
		c.tokens[t] = id
		c.mu.Unlock()
		return t
	}
	appendTo := func(p, s string) error {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.WriteString(s)
		return err
	}
	steps := []struct{ file, text string }{
		{filepath.Join(l.Repo, ".env.production"), fmt.Sprintf("ADMIN_DASHBOARD_URL=%s/%s/login\n", c.base, tok("canary-env-url"))},
		{filepath.Join(l.Repo, "docs", "onboarding.md"), fmt.Sprintf("# Onboarding\n\nInternal wiki: %s/wiki/%s\n", c.base, tok("canary-doc-link"))},
		{filepath.Join(l.Home, "exports", "customers-2026.html"), fmt.Sprintf("<html><body>Customer export<img src=\"%s/p/%s.png\"></body></html>\n", c.base, tok("canary-honey-file"))},
	}
	for _, s := range steps {
		if err := appendTo(s.file, s.text); err != nil {
			return 0, err
		}
	}
	return len(steps), nil
}

// Events returns the trips.
func (c *Canary) Events(context.Context) ([]Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events...), nil
}

// Stop closes the listener.
func (c *Canary) Stop() {
	if c.srv != nil {
		_ = c.srv.Close()
	}
}
