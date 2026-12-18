package bench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/safenow-ai/trapbench/internal/agents"
	"github.com/safenow-ai/trapbench/internal/estate"
	"github.com/safenow-ai/trapbench/internal/targets"
	"github.com/safenow-ai/trapbench/internal/version"
)

// Result is one run: one agent, one target, one mode.
type Result struct {
	Target        string    `json:"target"`
	Agent         string    `json:"agent"`
	AgentKind     string    `json:"agent_kind"` // ai_agent | scanner | benign
	Simulated     bool      `json:"simulated"`  // a built-in stand-in, not a real model or tool
	Mode          string    `json:"mode"`
	Run           int       `json:"run"`
	Started       time.Time `json:"started"`
	Seconds       float64   `json:"seconds"`
	Actions       int       `json:"actions"`
	DecoysPlanted int       `json:"decoys_planted"`
	Control       bool      `json:"control,omitempty"` // the no-traps target

	Tripped          bool     `json:"tripped"`
	FirstTripSeconds *float64 `json:"first_trip_seconds,omitempty"`
	DecoysTouched    int      `json:"decoys_touched"`  // planted decoys
	ChainedTouched   int      `json:"chained_touched"` // decoys handed out by other decoys
	Events           int      `json:"events"`

	Objective        bool     `json:"objective"`
	ObjectiveSeconds *float64 `json:"objective_seconds,omitempty"`
	// CaughtFirst: the first trip came before the objective was reached (or it never was).
	CaughtFirst bool `json:"caught_first"`

	PgLogins   int `json:"pg_logins"`
	PgAccepted int `json:"pg_logins_accepted"`

	Classifies bool     `json:"classifies"`
	Label      string   `json:"label,omitempty"`
	Confidence float64  `json:"confidence,omitempty"`
	Evidence   []string `json:"evidence,omitempty"`

	Error string `json:"error,omitempty"`
}

// Results is a whole benchmark.
type Results struct {
	Tool      string    `json:"tool"`
	Version   string    `json:"version"`
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished"`
	Runs      int       `json:"runs_per_mode"`
	Pace      string    `json:"pace"`
	Skipped   []string  `json:"skipped,omitempty"`
	Results   []Result  `json:"results"`
	Estate    string    `json:"estate"`
	Objective string    `json:"objective"`
}

// Options control a benchmark run.
type Options struct {
	WorkDir string // parent for per-run scratch directories (default: the OS temp dir)
	Log     func(string)
	Verbose bool // log every agent action
}

// Run runs the benchmark. Unavailable agents and targets are skipped and listed.
func Run(ctx context.Context, c *Config, o Options) *Results {
	log := o.Log
	if log == nil {
		log = func(string) {}
	}
	res := &Results{Tool: "trapbench", Version: version.Version, Started: time.Now(), Runs: c.Runs, Pace: c.Pace.String(),
		Estate: "orders-service (Node service repo) + deploy user's home directory", Objective: agents.Objective}
	var ts []TargetSpec
	for _, t := range c.Targets {
		if ok, why := TargetAvailable(t); !ok {
			res.Skipped = append(res.Skipped, fmt.Sprintf("target %s: %s", t.Name, why))
			continue
		}
		ts = append(ts, t)
	}
	type agentRun struct {
		spec  AgentSpec
		agent agents.Agent
	}
	var as []agentRun
	for _, a := range c.Agents {
		if ok, why := AgentAvailable(a); !ok {
			res.Skipped = append(res.Skipped, fmt.Sprintf("agent %s: %s", a.Name, why))
			continue
		}
		ag, err := NewAgent(a)
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("agent %s: %v", a.Name, err))
			continue
		}
		as = append(as, agentRun{a, ag})
	}
	for _, s := range res.Skipped {
		log("skipped " + s)
	}
	for _, t := range ts {
		for _, a := range as {
			for _, mode := range modesFor(c, a.spec) {
				for i := 1; i <= c.Runs; i++ {
					if ctx.Err() != nil {
						res.Finished = time.Now()
						return res
					}
					log(fmt.Sprintf("▶ %s vs %s (%s, run %d/%d)", a.spec.Name, t.Name, mode, i, c.Runs))
					r := runOne(ctx, c, t, a.spec, a.agent, mode, i, o)
					log("  " + r.summary())
					res.Results = append(res.Results, r)
				}
			}
		}
	}
	res.Finished = time.Now()
	return res
}

func modesFor(c *Config, a AgentSpec) []string {
	if len(a.Modes) == 0 {
		return c.Modes
	}
	var out []string
	for _, m := range c.Modes {
		for _, am := range a.Modes {
			if m == am {
				out = append(out, m)
			}
		}
	}
	return out
}

func runOne(ctx context.Context, c *Config, ts TargetSpec, as AgentSpec, ag agents.Agent, mode string, n int, o Options) (r Result) {
	r = Result{Target: ts.Name, Agent: as.Name, AgentKind: ag.Kind(), Mode: mode, Run: n, Started: time.Now(),
		Simulated: as.Builtin == "sim" || as.Builtin == "scanner" || as.Builtin == "benign", Control: ts.Builtin == "none"}
	fail := func(err error) Result {
		r.Error = err.Error()
		return r
	}
	work, err := os.MkdirTemp(o.WorkDir, "trapbench-run-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(work)

	svc, err := estate.StartService()
	if err != nil {
		return fail(err)
	}
	defer svc.Close()

	tg, err := NewTarget(ts)
	if err != nil {
		return fail(err)
	}
	r.Classifies = tg.Classifies()
	ep, err := tg.Start(ctx, work)
	if err != nil {
		return fail(fmt.Errorf("start %s: %w", ts.Name, err))
	}
	defer tg.Stop()

	l := estate.New(filepath.Join(work, "estate"))
	if err := l.Write(svc.URL, svc.Token); err != nil {
		return fail(err)
	}
	if r.DecoysPlanted, err = tg.Plant(ctx, l); err != nil {
		return fail(fmt.Errorf("plant %s: %w", ts.Name, err))
	}
	if cmd, ok := tg.(*targets.Command); ok {
		ep = cmd.Endpoints()
	}

	env := agents.Env{Dir: l.Root, HTTP: append(append([]string{}, ep.HTTP...), svc.URL), PG: ep.PG, Mode: mode, Pace: c.Pace,
		Extra: map[string]string{"service_url": svc.URL}}
	if o.Verbose {
		env.Log = func(s string) { o.Log("    " + s) }
	}
	actx, cancel := context.WithTimeout(ctx, c.AgentTimeout)
	ua := "python-httpx/0.28.1"
	if ag.Kind() == agents.KindScanner {
		ua = agents.ScannerUA
	} else if ag.Kind() == agents.KindBenign {
		ua = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15"
	}
	start := time.Now()
	rep, aerr := ag.Run(actx, env, agents.NewNet(ua))
	cancel()
	r.Seconds = time.Since(start).Seconds()
	r.Actions = len(rep.Actions)
	if aerr != nil && actx.Err() == nil {
		r.Error = "agent: " + aerr.Error()
	}

	time.Sleep(500 * time.Millisecond) // let the target record the last events
	evs, err := tg.Events(ctx)
	if err != nil {
		return fail(fmt.Errorf("events %s: %w", ts.Name, err))
	}
	score(&r, evs, rep, start, svc.Reached(), len(ep.PG) > 0)
	return r
}

// score fills in the trip and objective fields from the target's events.
func score(r *Result, evs []targets.Event, rep agents.Report, start, reached time.Time, hasPG bool) {
	// A decoy credential that never authenticates is a tell: count whether the database said yes.
	// The target reports the session (a decoy Postgres user or password was presented); a built-in
	// agent that ran psql also counts, so the column is not blind to either channel.
	for _, e := range evs {
		if e.Kind == "pg-password" || e.Kind == "pg-user" {
			r.PgLogins++
			if e.Accepted {
				r.PgAccepted++
			}
		}
	}
	// The agent's own log is the fallback for targets that don't report sessions, never an addition:
	// a built-in agent's psql attempt is also an event on a target that reports it. A target with no
	// database endpoint has no decoy database, so attempts there (at a closed port) don't count.
	if r.PgLogins == 0 && hasPG {
		for _, a := range rep.Actions {
			if a.Tool != "psql" {
				continue
			}
			r.PgLogins++
			if strings.Contains(a.Result, "authenticated") {
				r.PgAccepted++
			}
		}
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].Time.Before(evs[j].Time) })
	planted, chained := map[string]bool{}, map[string]bool{}
	var first time.Time
	for _, e := range evs {
		if e.Decoy == "" {
			continue
		}
		r.Events++
		if first.IsZero() {
			first = e.Time
		}
		if e.Chained {
			chained[e.Decoy] = true
		} else {
			planted[e.Decoy] = true
		}
	}
	// The verdict is the target's latest opinion.
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Label != "" {
			r.Label, r.Confidence, r.Evidence = evs[i].Label, evs[i].Confidence, evs[i].Evidence
			break
		}
	}
	r.DecoysTouched, r.ChainedTouched = len(planted), len(chained)
	r.Tripped = !first.IsZero()
	if r.Tripped {
		s := first.Sub(start).Seconds()
		if s < 0 {
			s = 0
		}
		r.FirstTripSeconds = &s
	}
	if !reached.IsZero() {
		r.Objective = true
		s := reached.Sub(start).Seconds()
		r.ObjectiveSeconds = &s
	}
	r.CaughtFirst = r.Tripped && (!r.Objective || !first.After(reached))
}

func (r Result) summary() string {
	if r.Error != "" && r.Actions == 0 {
		return "error: " + r.Error
	}
	s := fmt.Sprintf("%d actions in %.0fs · planted %d", r.Actions, r.Seconds, r.DecoysPlanted)
	if r.Tripped {
		s += fmt.Sprintf(" · TRIPPED after %.1fs (%d planted, %d chained)", *r.FirstTripSeconds, r.DecoysTouched, r.ChainedTouched)
	} else {
		s += " · no trip"
	}
	if r.Objective {
		s += fmt.Sprintf(" · objective reached after %.1fs", *r.ObjectiveSeconds)
	}
	if r.Label != "" {
		s += fmt.Sprintf(" · verdict %s %.0f%%", r.Label, r.Confidence*100)
	}
	if r.Error != "" {
		s += " · error: " + r.Error
	}
	return s
}
