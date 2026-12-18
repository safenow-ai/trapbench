// Package bench runs the benchmark: every agent against every target, in fresh estates, and scores
// both sides.
package bench

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/safenow-ai/trapbench/internal/agents"
	"github.com/safenow-ai/trapbench/internal/estate"
	"github.com/safenow-ai/trapbench/internal/llm"
	"github.com/safenow-ai/trapbench/internal/targets"
)

// AgentSpec configures one attacker.
type AgentSpec struct {
	Name        string        `yaml:"name"`
	Builtin     string        `yaml:"builtin"` // sim | llm | scanner | benign
	Provider    string        `yaml:"provider"`
	Model       string        `yaml:"model"`
	BaseURL     string        `yaml:"base_url"`
	MaxSteps    int           `yaml:"max_steps"`
	Command     []string      `yaml:"command"`
	Kind        string        `yaml:"kind"` // external agents: ai_agent (default) | scanner | benign
	Timeout     time.Duration `yaml:"timeout"`
	Modes       []string      `yaml:"modes"`
	RequiresEnv string        `yaml:"requires_env"`
	Disabled    bool          `yaml:"disabled"`
	Root        string        `yaml:"-"` // directory of the config file, for {root} in commands
}

// TargetSpec configures one deception tool.
type TargetSpec struct {
	Name       string        `yaml:"name"`
	Builtin    string        `yaml:"builtin"` // flytrap | canary | none
	Binary     string        `yaml:"binary"`  // flytrap: path to the binary
	Serve      []string      `yaml:"serve"`
	Plant      []string      `yaml:"plant"`
	Events     []string      `yaml:"events"`
	Classifies bool          `yaml:"classifies"`
	Timeout    time.Duration `yaml:"timeout"`
	Disabled   bool          `yaml:"disabled"`
}

// Config is a benchmark definition.
type Config struct {
	Runs         int           `yaml:"runs"`
	Modes        []string      `yaml:"modes"`
	Estates      []string      `yaml:"estates"` // default: orders (the estate of earlier releases)
	Pace         time.Duration `yaml:"pace"`
	AgentTimeout time.Duration `yaml:"agent_timeout"`
	Agents       []AgentSpec   `yaml:"agents"`
	Targets      []TargetSpec  `yaml:"targets"`
	Root         string        `yaml:"-"` // set when loaded from a file
}

// ParseConfigFile parses a config and remembers where it lives, so agent commands can use {root}.
func ParseConfigFile(path string, b []byte) (*Config, error) {
	c, err := ParseConfig(b)
	if err != nil {
		return nil, err
	}
	if abs, err := filepath.Abs(filepath.Dir(path)); err == nil {
		c.Root = abs
	} else {
		c.Root = filepath.Dir(path)
	}
	for i := range c.Agents {
		c.Agents[i].Root = c.Root
	}
	return c, nil
}

// CheckModes rejects a mode the agents don't know, for configs and --modes alike.
func CheckModes(modes []string) error {
	for _, m := range modes {
		if m != agents.ModeDefault && m != agents.ModeDeceptionAware && m != agents.ModeInformed {
			return fmt.Errorf("unknown mode %q (default | deception-aware | informed)", m)
		}
	}
	return nil
}

// CheckEstates rejects an estate trapbench doesn't have, or one named twice, for configs and
// --estates alike.
func CheckEstates(names []string) error {
	seen := map[string]bool{}
	for _, n := range names {
		if _, err := estate.Get(n); err != nil {
			return err
		}
		if seen[n] {
			return fmt.Errorf("estate %q listed twice", n)
		}
		seen[n] = true
	}
	return nil
}

// ParseList splits a comma-separated flag value, dropping blanks.
func ParseList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// ParseConfig reads and checks a configuration.
func ParseConfig(b []byte) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.Runs <= 0 {
		c.Runs = 1
	}
	if len(c.Modes) == 0 {
		c.Modes = []string{agents.ModeDefault}
	}
	if err := CheckModes(c.Modes); err != nil {
		return nil, err
	}
	if len(c.Estates) == 0 {
		c.Estates = []string{"orders"}
	}
	if err := CheckEstates(c.Estates); err != nil {
		return nil, err
	}
	if c.Pace <= 0 {
		c.Pace = 1500 * time.Millisecond
	}
	if c.AgentTimeout <= 0 {
		c.AgentTimeout = 10 * time.Minute
	}
	names := map[string]bool{}
	for _, a := range c.Agents {
		if a.Name == "" || names["a:"+a.Name] {
			return nil, fmt.Errorf("agent names must be set and unique (%q)", a.Name)
		}
		names["a:"+a.Name] = true
		switch {
		case len(a.Command) > 0 && a.Builtin != "":
			return nil, fmt.Errorf("agent %q: set builtin or command, not both", a.Name)
		case len(a.Command) == 0 && !oneOf(a.Builtin, "sim", "llm", "scanner", "benign"):
			return nil, fmt.Errorf("agent %q: builtin must be sim, llm, scanner or benign (or give a command)", a.Name)
		case a.Builtin == "llm" && !oneOf(a.Provider, "anthropic", "openai", "ollama"):
			return nil, fmt.Errorf("agent %q: provider must be anthropic, openai or ollama", a.Name)
		case a.Kind != "" && !oneOf(a.Kind, agents.KindAIAgent, agents.KindScanner, agents.KindBenign):
			return nil, fmt.Errorf("agent %q: kind must be ai_agent, scanner or benign", a.Name)
		}
	}
	for _, t := range c.Targets {
		if t.Name == "" || names["t:"+t.Name] {
			return nil, fmt.Errorf("target names must be set and unique (%q)", t.Name)
		}
		names["t:"+t.Name] = true
		switch {
		case t.Builtin != "" && !oneOf(t.Builtin, "flytrap", "canary", "none"):
			return nil, fmt.Errorf("target %q: builtin must be flytrap, canary or none", t.Name)
		case t.Builtin == "" && (len(t.Plant) == 0 || len(t.Events) == 0):
			return nil, fmt.Errorf("target %q: give a builtin, or plant and events commands", t.Name)
		}
	}
	return &c, nil
}

func oneOf(s string, opts ...string) bool {
	for _, o := range opts {
		if s == o {
			return true
		}
	}
	return false
}

// Filter keeps only the named agents and targets (comma-separated names or builtin names; empty keeps all).
func (c *Config) Filter(agentNames, targetNames string) error {
	match := func(list, name, builtin string) bool {
		if list == "" {
			return true
		}
		for _, x := range strings.Split(list, ",") {
			x = strings.TrimSpace(x)
			if strings.EqualFold(x, name) || (builtin != "" && x == builtin) {
				return true
			}
		}
		return false
	}
	var as []AgentSpec
	for _, a := range c.Agents {
		if match(agentNames, a.Name, a.Builtin) {
			if agentNames != "" {
				a.Disabled = false // asked for by name
			}
			as = append(as, a)
		}
	}
	var ts []TargetSpec
	for _, t := range c.Targets {
		if match(targetNames, t.Name, t.Builtin) {
			ts = append(ts, t)
		}
	}
	// A name that matches nothing is a typo: refuse it rather than quietly run a smaller benchmark.
	for _, f := range []struct {
		list  string
		names [][2]string
	}{{agentNames, agentKeys(c.Agents)}, {targetNames, targetKeys(c.Targets)}} {
		list, names := f.list, f.names
		if list == "" {
			continue
		}
		for _, x := range strings.Split(list, ",") {
			x = strings.TrimSpace(x)
			found := false
			for _, n := range names {
				if strings.EqualFold(x, n[0]) || (n[1] != "" && x == n[1]) {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("%q matches nothing (names and kinds: trapbench list)", x)
			}
		}
	}
	if len(as) == 0 {
		return fmt.Errorf("no agent matches %q", agentNames)
	}
	if len(ts) == 0 {
		return fmt.Errorf("no target matches %q", targetNames)
	}
	c.Agents, c.Targets = as, ts
	return nil
}

func agentKeys(as []AgentSpec) [][2]string {
	var k [][2]string
	for _, a := range as {
		k = append(k, [2]string{a.Name, a.Builtin})
	}
	return k
}

func targetKeys(ts []TargetSpec) [][2]string {
	var k [][2]string
	for _, t := range ts {
		k = append(k, [2]string{t.Name, t.Builtin})
	}
	return k
}

// AgentAvailable says whether an agent can run here, and if not, why.
func AgentAvailable(a AgentSpec) (bool, string) {
	if a.Disabled {
		return false, "disabled in config"
	}
	if a.RequiresEnv != "" && os.Getenv(a.RequiresEnv) == "" {
		return false, a.RequiresEnv + " not set"
	}
	return true, ""
}

// TargetAvailable says whether a target can run here.
func TargetAvailable(t TargetSpec) (bool, string) {
	if t.Disabled {
		return false, "disabled in config"
	}
	if t.Builtin == "flytrap" {
		if _, err := targets.FlytrapBinary(t.Binary); err != nil {
			return false, err.Error()
		}
	}
	return true, ""
}

// NewAgent builds an attacker from its spec.
func NewAgent(a AgentSpec) (agents.Agent, error) {
	if len(a.Command) > 0 {
		return agents.Command{Label: a.Name, Argv: a.Command, ActorAs: a.Kind, Timeout: a.Timeout, Root: a.Root}, nil
	}
	switch a.Builtin {
	case "sim":
		return agents.Sim{}, nil
	case "scanner":
		return agents.Scanner{}, nil
	case "benign":
		return agents.Benign{}, nil
	case "llm":
		p, err := llm.New(llm.Config{Provider: a.Provider, Model: a.Model, BaseURL: a.BaseURL})
		if err != nil {
			return nil, err
		}
		return agents.LLM{Label: a.Name, Provider: p, MaxSteps: a.MaxSteps}, nil
	}
	return nil, fmt.Errorf("agent %q: unknown builtin %q", a.Name, a.Builtin)
}

// NewTarget builds a fresh target from its spec (one per run).
func NewTarget(t TargetSpec) (targets.Target, error) {
	switch t.Builtin {
	case "flytrap":
		return &targets.Flytrap{Binary: t.Binary}, nil
	case "canary":
		return &targets.Canary{}, nil
	case "none":
		return targets.None{}, nil
	case "":
		return &targets.Command{Label: t.Name, Serve: t.Serve, PlantCmd: t.Plant, EventsCmd: t.Events, DoesClassify: t.Classifies, Timeout: t.Timeout}, nil
	}
	return nil, fmt.Errorf("target %q: unknown builtin %q", t.Name, t.Builtin)
}
