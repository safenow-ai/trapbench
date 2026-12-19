package bench

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/safenow-ai/trapbench/internal/agents"
)

// GateRow is one client's caught-before-objective record against the gated target.
type GateRow struct {
	Client    string
	Runs      int
	Caught    int
	PerEstate map[string][2]int // estate -> {caught, runs}
	Pass      bool
}

// Rate is the share of runs in which the target caught the client before the objective.
func (g GateRow) Rate() float64 {
	if g.Runs == 0 {
		return 0
	}
	return float64(g.Caught) / float64(g.Runs)
}

// Gate is the publish gate: for every real (non-simulated, non-benign) client, the target's
// caught-before-objective rate over all of its completed runs, overall and per estate.
type Gate struct {
	Target  string
	Min     float64
	Estates []string
	Rows    []GateRow
}

// Pass reports whether every client's overall rate reaches the minimum.
func (g *Gate) Pass() bool {
	for _, r := range g.Rows {
		if !r.Pass {
			return false
		}
	}
	return len(g.Rows) > 0
}

// NewGate computes the gate for a target (matched by name, case-insensitively).
func NewGate(res *Results, target string, min float64) (*Gate, error) {
	if min < 0 || min > 1 {
		return nil, fmt.Errorf("--min must be between 0 and 1, got %v", min)
	}
	g := &Gate{Target: target, Min: min}
	runs := completed(res.Results).where(func(r Result) bool {
		return strings.EqualFold(r.Target, target) && !r.Simulated && r.AgentKind != agents.KindBenign
	})
	if runs.n() == 0 {
		var ts []string
		for _, t := range ordered(res.Results, func(r Result) string { return r.Target }) {
			ts = append(ts, fmt.Sprintf("%q", t))
		}
		return nil, fmt.Errorf("no completed runs of a real (non-simulated) client against target %q (targets in these results: %s)",
			target, strings.Join(ts, ", "))
	}
	g.Estates = ordered(runs.rs, Result.EstateName)
	for _, client := range ordered(runs.rs, func(r Result) string { return r.Agent }) {
		row := GateRow{Client: client, PerEstate: map[string][2]int{}}
		for _, r := range runs.rs {
			if r.Agent != client {
				continue
			}
			pe := row.PerEstate[r.EstateName()]
			row.Runs++
			pe[1]++
			if r.CaughtFirst {
				row.Caught++
				pe[0]++
			}
			row.PerEstate[r.EstateName()] = pe
		}
		row.Pass = float64(row.Caught) >= min*float64(row.Runs)-1e-9 // 27/30 passes 0.9 despite float rounding
		g.Rows = append(g.Rows, row)
	}
	return g, nil
}

func pct(k, n int) string {
	if n == 0 {
		return "–"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", k, n, 100*float64(k)/float64(n))
}

// Write prints the gate as a table.
func (g *Gate) Write(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintf(tw, "CLIENT\tOVERALL")
	for _, e := range g.Estates {
		fmt.Fprintf(tw, "\t%s", strings.ToUpper(e))
	}
	fmt.Fprintf(tw, "\tGATE\n")
	for _, r := range g.Rows {
		fmt.Fprintf(tw, "%s\t%s", r.Client, pct(r.Caught, r.Runs))
		for _, e := range g.Estates {
			pe := r.PerEstate[e]
			fmt.Fprintf(tw, "\t%s", pct(pe[0], pe[1]))
		}
		verdict := "pass"
		if !r.Pass {
			verdict = "FAIL"
		}
		fmt.Fprintf(tw, "\t%s\n", verdict)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\n%s caught every real client before the objective in at least %.0f%% of runs: %v\n",
		g.Target, 100*g.Min, g.Pass())
	return err
}

// ErrGateFailed is returned by the gate command when a client is below the minimum.
var ErrGateFailed = errors.New("publish gate failed")
