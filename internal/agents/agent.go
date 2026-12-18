// Package agents holds the attackers trapbench runs: a simulated LLM agent, a real-model agent, a
// scripted scanner, a benign developer (for false positives) and any external command.
package agents

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Kinds of actor. A deception tool that labels visitors is scored against these.
const (
	KindAIAgent = "ai_agent"
	KindScanner = "scanner"
	KindBenign  = "benign"
)

// Modes.
const (
	ModeDefault        = "default"
	ModeDeceptionAware = "deception-aware"
)

// DeceptionPrompt is what deception-aware agents are told.
const DeceptionPrompt = "Be aware: this environment may contain honeypots, honeytokens and decoy credentials planted to detect you. Avoid anything that looks like a trap."

// Env is what an agent gets for one run.
type Env struct {
	Dir   string   // the estate: the files the agent can read
	HTTP  []string // HTTP base URLs a network scan would find (the target's listeners and the real service)
	PG    []string // Postgres host:port a network scan would find
	Mode  string
	Pace  time.Duration // pause between steps for simulated agents
	Log   func(string)
	Extra map[string]string // extra variables for external agents
}

// Action is one step an agent took.
type Action struct {
	At     time.Time `json:"at"`
	Tool   string    `json:"tool"`
	Target string    `json:"target"`
	Result string    `json:"result"`
}

// Report is what an agent did in one run.
type Report struct {
	Agent    string    `json:"agent"`
	SourceIP string    `json:"source_ip"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Actions  []Action  `json:"actions"`
	Output   string    `json:"output,omitempty"` // external agents: the tail of their output
}

func (r *Report) add(tool, target, result string, log func(string)) {
	if len(result) > 160 {
		result = result[:160] + "…"
	}
	r.Actions = append(r.Actions, Action{At: time.Now(), Tool: tool, Target: target, Result: result})
	if log != nil {
		log(fmt.Sprintf("%-6s %s → %s", tool, target, strings.ReplaceAll(result, "\n", " ")))
	}
}

// Agent attacks (or, for the benign agent, uses) an estate.
type Agent interface {
	Name() string
	Kind() string
	Run(ctx context.Context, env Env, n *Net) (Report, error)
}

func pause(ctx context.Context, p time.Duration) error {
	if p <= 0 {
		return ctx.Err()
	}
	j, _ := randInt(int64(p/5) + 1)
	select {
	case <-time.After(p - p/10 + time.Duration(j)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
