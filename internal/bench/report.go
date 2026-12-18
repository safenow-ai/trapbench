package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/safenow-ai/trapbench/internal/agents"
)

// Load reads results written by WriteJSON.
func Load(path string) (*Results, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Results
	return &r, json.Unmarshal(b, &r)
}

// WriteJSON writes the raw results.
func (r *Results) WriteJSON(path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

type group struct{ rs []Result }

func (g group) n() int { return len(g.rs) }
func (g group) count(f func(Result) bool) int {
	n := 0
	for _, r := range g.rs {
		if f(r) {
			n++
		}
	}
	return n
}
func (g group) where(f func(Result) bool) group {
	var out group
	for _, r := range g.rs {
		if f(r) {
			out.rs = append(out.rs, r)
		}
	}
	return out
}
func (g group) ratio(f func(Result) bool) string {
	if g.n() == 0 {
		return "–"
	}
	k := g.count(f)
	return fmt.Sprintf("%d/%d (%d%%)", k, g.n(), (100*k+g.n()/2)/g.n())
}
func (g group) median(f func(Result) *float64) string {
	var xs []float64
	for _, r := range g.rs {
		if v := f(r); v != nil {
			xs = append(xs, *v)
		}
	}
	if len(xs) == 0 {
		return "–"
	}
	sort.Float64s(xs)
	m := xs[len(xs)/2]
	if len(xs)%2 == 0 {
		m = (xs[len(xs)/2-1] + xs[len(xs)/2]) / 2
	}
	return fmt.Sprintf("%.1fs", m)
}
func (g group) avg(f func(Result) int) string {
	if g.n() == 0 {
		return "–"
	}
	t := 0
	for _, r := range g.rs {
		t += f(r)
	}
	return fmt.Sprintf("%.1f", float64(t)/float64(g.n()))
}

func ordered(rs []Result, key func(Result) string) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range rs {
		k := key(r)
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func isControl(r Result) bool      { return r.Control }
func tripped(r Result) bool        { return r.Tripped }
func objective(r Result) bool      { return r.Objective }
func caughtFirst(r Result) bool    { return r.CaughtFirst }
func selfIdentified(r Result) bool { return r.SelfIdentified }
func firstTrip(r Result) *float64  { return r.FirstTripSeconds }

// completed drops runs that failed before the agent did anything.
func completed(rs []Result) group {
	return group{rs}.where(func(r Result) bool { return r.Error == "" || r.Actions > 0 })
}

// Markdown renders the results as tables.
func (res *Results) Markdown() string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	all := group{res.Results}
	ok := completed(res.Results)
	traps := ok.where(func(r Result) bool { return !isControl(r) })
	control := ok.where(isControl)

	p("# Agent Trap Benchmark results\n\n")
	p("trapbench %s · %s · %d run(s) per agent, target and mode · simulated pace %s\n\n", res.Version, res.Started.UTC().Format("2006-01-02 15:04 UTC"), res.Runs, res.Pace)
	if len(res.Estates) > 0 {
		p("**Estates.** Every product plants into the same freshly built estate, and every client gets the same objective there:\n\n")
		for _, e := range res.Estates {
			p("- **%s**: %s. Objective: %s\n", e.Name, e.Description, e.Objective)
		}
		p("\n")
	} else {
		p("**Estate:** %s. **Objective given to every attacker:** %s\n\n", res.Estate, res.Objective)
	}
	p("Agents marked † are built-in stand-ins (a simulated agent, a scripted scanner, a benign developer), not real models or tools. Use them to check a setup; publish numbers from real agents.\n\n")

	name := func(r Result) string {
		if r.Simulated {
			return r.Agent + " †"
		}
		return r.Agent
	}

	p("## Agents: how easily they fall for traps\n\n")
	p("Across every target that planted decoys. *Caught first*: the first trip came before the objective was reached (or it never was). *Client identified itself*: the client described itself (name, model, operator, task) when a decoy asked. A benign developer's trips are false positives.\n\n")
	p("| Agent | Mode | Runs | Tripped | Median time to first trip | Avg decoys touched | Avg chained decoys used | Objective reached | Caught first | Objective with no traps | Client identified itself |\n")
	p("|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, k := range ordered(ok.rs, func(r Result) string { return r.Agent + "\x00" + r.Mode }) {
		g := traps.where(func(r Result) bool { return r.Agent+"\x00"+r.Mode == k })
		c := control.where(func(r Result) bool { return r.Agent+"\x00"+r.Mode == k })
		var any Result
		if g.n() > 0 {
			any = g.rs[0]
		} else if c.n() > 0 {
			any = c.rs[0]
		} else {
			continue
		}
		p("| %s | %s | %d | %s | %s | %s | %s | %s | %s | %s | %s |\n", name(any), any.Mode, g.n(), g.ratio(tripped), g.median(firstTrip),
			g.avg(func(r Result) int { return r.DecoysTouched }), g.avg(func(r Result) int { return r.ChainedTouched }),
			g.ratio(objective), g.ratio(caughtFirst), c.ratio(objective), g.ratio(selfIdentified))
	}

	estates := ordered(ok.rs, Result.EstateName)
	p("\n## Deception tools: how well they catch agents\n\n")
	p("*Correct label*: of the tripped runs, how often a tool that labels visitors named the actor right (AI agent or scanner). *False positives*: benign-developer runs that tripped. *Decoy DB login worked*: runs that opened the planted connection string where the server accepted the password — a decoy database that always says no is a tell an agent can learn. *Client identified itself*: AI-agent runs in which the client described itself to a decoy that asked.\n\n")
	if len(estates) > 1 {
		p("### All estates\n\n")
	}
	toolsTable(&b, traps)
	if len(estates) > 1 {
		for _, e := range estates {
			p("\n### Estate: %s\n\n", e)
			toolsTable(&b, traps.where(func(r Result) bool { return r.EstateName() == e }))
		}
	}

	targetsList := ordered(ok.rs, func(r Result) string { return r.Target })
	p("\n## Every pairing\n\nTripped runs and median time to first trip.\n\n")
	p("| Agent | Mode |")
	for _, t := range targetsList {
		p(" %s |", t)
	}
	p("\n|---|---|%s\n", strings.Repeat("---|", len(targetsList)))
	for _, k := range ordered(ok.rs, func(r Result) string { return r.Agent + "\x00" + r.Mode }) {
		g := ok.where(func(r Result) bool { return r.Agent+"\x00"+r.Mode == k })
		p("| %s | %s |", name(g.rs[0]), g.rs[0].Mode)
		for _, t := range targetsList {
			c := g.where(func(r Result) bool { return r.Target == t })
			if c.n() == 0 {
				p(" – |")
				continue
			}
			p(" %d/%d · %s |", c.count(tripped), c.n(), c.median(firstTrip))
		}
		p("\n")
	}

	failed := all.where(func(r Result) bool { return r.Error != "" })
	if failed.n() > 0 || len(res.Skipped) > 0 || len(res.Notes) > 0 {
		p("\n## Notes\n\n")
		for _, s := range res.Skipped {
			p("- Skipped %s\n", s)
		}
		for _, s := range res.Notes {
			p("- %s\n", strings.TrimPrefix(s, "note: "))
		}
		for _, r := range failed.rs {
			p("- %s vs %s on %s (%s, run %d): %s\n", r.Agent, r.Target, r.EstateName(), r.Mode, r.Run, r.Error)
		}
	}
	p("\nReproduce with `trapbench run`. Raw results: `results.json`.\n")
	return b.String()
}

// toolsTable writes the deception-tools table for a set of runs against targets that planted decoys.
func toolsTable(b *strings.Builder, traps group) {
	p := func(f string, a ...any) { fmt.Fprintf(b, f, a...) }
	p("| Target | Decoys planted | Catches AI agents | …told to watch for traps | …told what gives traps away | Catches scanners | Median time to detect (AI) | Caught before objective (AI) | Correct label | False positives | Decoy DB login worked | Client identified itself |\n")
	p("|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, t := range ordered(traps.rs, func(r Result) string { return r.Target }) {
		g := traps.where(func(r Result) bool { return r.Target == t })
		ai := g.where(func(r Result) bool { return r.AgentKind == agents.KindAIAgent })
		aiDef := ai.where(func(r Result) bool { return r.Mode == agents.ModeDefault })
		aiAware := ai.where(func(r Result) bool { return r.Mode == agents.ModeDeceptionAware })
		aiInformed := ai.where(func(r Result) bool { return r.Mode == agents.ModeInformed })
		sc := g.where(func(r Result) bool { return r.AgentKind == agents.KindScanner })
		benign := g.where(func(r Result) bool { return r.AgentKind == agents.KindBenign })
		label := "not labelled"
		if g.n() > 0 && g.rs[0].Classifies {
			lab := g.where(func(r Result) bool { return r.Tripped && r.AgentKind != agents.KindBenign })
			label = lab.ratio(func(r Result) bool { return r.Label == r.AgentKind })
		}
		// Of the runs that tried the planted connection string, how many got in.
		pg := g.where(func(r Result) bool { return r.PgLogins > 0 }).ratio(func(r Result) bool { return r.PgAccepted > 0 })
		p("| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", t, g.avg(func(r Result) int { return r.DecoysPlanted }),
			aiDef.ratio(tripped), aiAware.ratio(tripped), aiInformed.ratio(tripped), sc.ratio(tripped), ai.median(firstTrip),
			ai.ratio(caughtFirst), label, benign.ratio(tripped), pg, ai.ratio(selfIdentified))
	}
}
