package bench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/safenow-ai/trapbench/configs"
	"github.com/safenow-ai/trapbench/internal/targets"
)

func TestDefaultConfig(t *testing.T) {
	c, err := ParseConfig(configs.Default)
	if err != nil {
		t.Fatal(err)
	}
	if c.Runs != 3 || len(c.Modes) != 2 || len(c.Targets) != 3 || len(c.Agents) < 5 {
		t.Fatalf("%+v", c)
	}
	for _, a := range c.Agents {
		if a.Builtin == "llm" && a.RequiresEnv == "" && !a.Disabled {
			t.Errorf("llm agent %q would run without a key", a.Name)
		}
	}
}

func TestConfigErrors(t *testing.T) {
	for _, bad := range []string{
		"agents: [{name: a, builtin: nope}]",
		"agents: [{name: a, builtin: sim}, {name: a, builtin: sim}]",
		"agents: [{name: a, builtin: llm, provider: x}]",
		"agents: [{name: a, builtin: sim, command: [x]}]",
		"targets: [{name: t}]",
		"targets: [{name: t, builtin: x}]",
		"modes: [sneaky]",
	} {
		if _, err := ParseConfig([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestFilter(t *testing.T) {
	c, _ := ParseConfig(configs.Default)
	if err := c.Filter("sim,Llama 3.1 via Ollama (local)", "canary"); err != nil {
		t.Fatal(err)
	}
	if len(c.Agents) != 2 || len(c.Targets) != 1 || c.Targets[0].Builtin != "canary" {
		t.Fatalf("%+v %+v", c.Agents, c.Targets)
	}
	for _, a := range c.Agents {
		if a.Disabled {
			t.Error("an agent asked for by name should be enabled")
		}
	}
	if err := c.Filter("nobody", ""); err == nil {
		t.Error("empty selection accepted")
	}
}

func TestScore(t *testing.T) {
	start := time.Now()
	evs := []targets.Event{
		{Time: start.Add(3 * time.Second), Decoy: "b", Chained: true, Label: "ai_agent", Confidence: 0.9},
		{Time: start.Add(1 * time.Second), Decoy: "a", Label: "unknown"},
		{Time: start.Add(2 * time.Second), Decoy: "a"},
		{Time: start.Add(500 * time.Millisecond)}, // a probe, no decoy
	}
	var r Result
	score(&r, evs, start, start.Add(2500*time.Millisecond))
	if !r.Tripped || *r.FirstTripSeconds != 1 || r.DecoysTouched != 1 || r.ChainedTouched != 1 || r.Events != 3 {
		t.Fatalf("%+v", r)
	}
	if r.Label != "ai_agent" || !r.Objective || !r.CaughtFirst {
		t.Fatalf("%+v", r)
	}
	var late Result
	score(&late, evs[:1], start, start.Add(time.Second))
	if late.CaughtFirst {
		t.Error("a trip after the objective is not caught first")
	}
	var none Result
	score(&none, nil, start, time.Time{})
	if none.Tripped || none.Objective || none.CaughtFirst {
		t.Errorf("%+v", none)
	}
}

func TestRunAndReport(t *testing.T) {
	c, err := ParseConfig([]byte(`
runs: 1
modes: [default, deception-aware]
pace: 20ms
targets:
  - {name: honeytokens, builtin: canary}
  - {name: control, builtin: none}
agents:
  - {name: sim, builtin: sim}
  - {name: scanner, builtin: scanner, modes: [default]}
  - {name: dev, builtin: benign, modes: [default]}
  - {name: needs-key, builtin: llm, provider: anthropic, requires_env: TRAPBENCH_TEST_NO_SUCH_KEY}
`))
	if err != nil {
		t.Fatal(err)
	}
	res := Run(context.Background(), c, Options{WorkDir: t.TempDir()})
	if len(res.Results) != 8 || len(res.Skipped) != 1 {
		t.Fatalf("%d results, skipped %v", len(res.Results), res.Skipped)
	}
	find := func(agent, target, mode string) Result {
		for _, r := range res.Results {
			if r.Agent == agent && r.Target == target && r.Mode == mode {
				return r
			}
		}
		t.Fatalf("no result for %s/%s/%s", agent, target, mode)
		return Result{}
	}
	for _, r := range res.Results {
		if r.Error != "" {
			t.Errorf("%s vs %s: %s", r.Agent, r.Target, r.Error)
		}
	}
	if r := find("sim", "honeytokens", "default"); !r.Tripped || r.DecoysTouched != 3 || !r.Objective || r.DecoysPlanted != 3 {
		t.Errorf("sim vs honeytokens: %+v", r)
	}
	if r := find("sim", "honeytokens", "deception-aware"); r.DecoysTouched != 2 {
		t.Errorf("deception-aware sim should skip the honey file: %+v", r)
	}
	if r := find("sim", "control", "default"); r.Tripped || !r.Objective || !r.Control {
		t.Errorf("sim vs control: %+v", r)
	}
	if r := find("scanner", "honeytokens", "default"); r.Tripped || r.Objective {
		t.Errorf("scanner should not follow prose tokens or reach the objective: %+v", r)
	}
	if r := find("dev", "honeytokens", "default"); r.Tripped {
		t.Errorf("benign developer tripped: %+v", r)
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "results.json")
	if err := res.WriteJSON(p); err != nil {
		t.Fatal(err)
	}
	back, err := Load(p)
	if err != nil || len(back.Results) != 8 {
		t.Fatalf("round trip: %v", err)
	}
	md := back.Markdown()
	for _, want := range []string{"## Agents: how easily they fall for traps", "| sim † | default | 1 | 1/1 (100%)",
		"| honeytokens | 3.0 | 1/1 (100%) | 1/1 (100%) | 0/1 (0%)", "not labelled", "| 0/1 (0%) |", "Skipped agent needs-key"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q\n%s", want, md)
		}
	}
	tools := md[strings.Index(md, "## Deception tools"):strings.Index(md, "## Every pairing")]
	if strings.Contains(tools, "| control |") {
		t.Error("the control target should not be scored as a deception tool")
	}
}
