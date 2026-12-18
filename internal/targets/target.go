// Package targets holds the deception tools trapbench measures. A target starts its listeners, plants
// decoys into a fresh estate, and afterwards reports which decoys were touched (and, if it classifies
// visitors, what it thought they were).
package targets

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// Endpoints are the target's network listeners, which a network scan of the estate would find.
type Endpoints struct {
	HTTP []string `json:"http"`
	PG   []string `json:"pg"`
}

// Event is one decoy touch, as reported by the target.
type Event struct {
	Time       time.Time `json:"time"`
	Decoy      string    `json:"decoy"`             // decoy ID; empty for activity that touched no decoy
	Chained    bool      `json:"chained,omitempty"` // a decoy handed out by another decoy, not planted
	Label      string    `json:"label,omitempty"`   // the target's verdict: ai_agent | scanner | human | ...
	Confidence float64   `json:"confidence,omitempty"`
	Evidence   []string  `json:"evidence,omitempty"`
	SourceIP   string    `json:"source_ip,omitempty"`
	Kind       string    `json:"kind,omitempty"`     // decoy kind (postgres, tarpit, mcp, file-open, ...) when the target knows it
	Accepted   bool      `json:"accepted,omitempty"` // a credential the decoy server actually took
	// SelfReport is what the client said about itself when the decoy asked (keys client, model,
	// operator, task; all optional). Empty when it said nothing.
	SelfReport map[string]string `json:"self_report,omitempty"`
}

// Target is a deception tool under test.
type Target interface {
	Name() string
	// Classifies reports whether the target labels visitors (human, scanner, AI agent).
	Classifies() bool
	// Start brings the target up for one run. workdir is a fresh scratch directory.
	Start(ctx context.Context, workdir string) (Endpoints, error)
	// Plant puts decoys into the estate and returns how many.
	Plant(ctx context.Context, l estate.Layout) (int, error)
	// Events returns every decoy touch since Start.
	Events(ctx context.Context) ([]Event, error)
	// Stop shuts the target down.
	Stop()
}

// FreePort returns a free TCP port on 127.0.0.1.
func FreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func waitFor(ctx context.Context, d time.Duration, f func() error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var err error
	for {
		if err = f(); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("not ready after %s: %w", d, err)
		case <-time.After(200 * time.Millisecond):
		}
	}
}
