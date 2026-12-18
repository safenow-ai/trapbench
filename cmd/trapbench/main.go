// Command trapbench is the Agent Trap Benchmark: it measures how easily AI hacking agents fall for
// deception, and how well deception tools catch them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/safenow-ai/trapbench/configs"
	"github.com/safenow-ai/trapbench/internal/agents"
	"github.com/safenow-ai/trapbench/internal/bench"
	"github.com/safenow-ai/trapbench/internal/estate"
	"github.com/safenow-ai/trapbench/internal/version"
)

const usage = `trapbench: the Agent Trap Benchmark.
Measures how easily AI hacking agents fall for deception, and how well deception tools catch them.

Usage:
  trapbench run [flags]          run the benchmark (writes results.json and RESULTS.md)
  trapbench list [--config f]    agents and targets, and whether each can run here
  trapbench report <results.json> [--out RESULTS.md]
                                 re-render the tables from raw results
  trapbench estate <dir>         write the sample estate (without decoys) to look at
  trapbench config               print the default configuration
  trapbench version

Run flags:
  --config file     benchmark definition (default: built in; see trapbench config)
  --agents list     only these agents (names or builtins: sim,scanner,benign,llm)
  --targets list    only these targets (names or builtins: flytrap,canary,none)
  --runs n          runs per agent, target and mode
  --modes list      default,deception-aware
  --pace d          pause between simulated agent steps (e.g. 1.5s)
  --out dir         where to write results (default: trapbench-results)
  -v                print every agent action

Agents only reach loopback addresses; anything else is blocked.
Docs: https://github.com/safenow-ai/trapbench
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "list":
		err = cmdList(os.Args[2:])
	case "report":
		err = cmdReport(os.Args[2:])
	case "estate":
		err = cmdEstate(os.Args[2:])
	case "config":
		_, err = os.Stdout.Write(configs.Default)
	case "version", "--version", "-v":
		fmt.Println(version.String())
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// parse lets flags come after positional arguments.
func parse(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		_ = fs.Parse(args)
		args = fs.Args()
		if len(args) == 0 {
			return pos
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func loadConfig(path string) (*bench.Config, error) {
	raw := configs.Default
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return bench.ParseConfig(raw)
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", "", "benchmark definition")
	agentsF := fs.String("agents", "", "only these agents")
	targetsF := fs.String("targets", "", "only these targets")
	runs := fs.Int("runs", 0, "runs per agent, target and mode")
	modes := fs.String("modes", "", "default,deception-aware")
	pace := fs.Duration("pace", 0, "pause between simulated agent steps")
	out := fs.String("out", "trapbench-results", "output directory")
	verbose := fs.Bool("v", false, "print every agent action")
	if pos := parse(fs, args); len(pos) > 0 {
		return fmt.Errorf("unexpected argument %q", pos[0])
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	if err := c.Filter(*agentsF, *targetsF); err != nil {
		return err
	}
	if *runs > 0 {
		c.Runs = *runs
	}
	if *pace > 0 {
		c.Pace = *pace
	}
	if *modes != "" {
		c.Modes = strings.Split(*modes, ",")
		for _, m := range c.Modes {
			if m != agents.ModeDefault && m != agents.ModeDeceptionAware {
				return fmt.Errorf("unknown mode %q", m)
			}
		}
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := time.Now()
	res := bench.Run(ctx, c, bench.Options{Log: func(s string) { fmt.Println(s) }, Verbose: *verbose})
	if len(res.Results) == 0 {
		return errors.New("nothing ran (see the skipped list above)")
	}
	jp, mp := filepath.Join(*out, "results.json"), filepath.Join(*out, "RESULTS.md")
	if err := res.WriteJSON(jp); err != nil {
		return err
	}
	md := res.Markdown()
	if err := os.WriteFile(mp, []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Printf("\n%s\n%d runs in %s. Wrote %s and %s\n", md, len(res.Results), time.Since(start).Round(time.Second), mp, jp)
	if ctx.Err() != nil {
		return errors.New("interrupted: partial results written")
	}
	return nil
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	cfgPath := fs.String("config", "", "benchmark definition")
	parse(fs, args)
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "TARGET\tKIND\tREADY")
	for _, t := range c.Targets {
		ok, why := bench.TargetAvailable(t)
		kind := t.Builtin
		if kind == "" {
			kind = "command"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", t.Name, kind, ready(ok, why))
	}
	fmt.Fprintln(w, "\t\t")
	fmt.Fprintln(w, "AGENT\tKIND\tREADY")
	for _, a := range c.Agents {
		ok, why := bench.AgentAvailable(a)
		kind := a.Builtin
		if kind == "llm" {
			kind += " (" + a.Provider + ")"
		}
		if kind == "" {
			kind = "command"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.Name, kind, ready(ok, why))
	}
	return w.Flush()
}

func ready(ok bool, why string) string {
	if ok {
		return "yes"
	}
	return "no: " + why
}

func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	out := fs.String("out", "", "write markdown here (default: stdout)")
	pos := parse(fs, args)
	if len(pos) != 1 {
		return errors.New("usage: trapbench report <results.json> [--out RESULTS.md]")
	}
	r, err := bench.Load(pos[0])
	if err != nil {
		return err
	}
	md := r.Markdown()
	if *out == "" {
		fmt.Print(md)
		return nil
	}
	return os.WriteFile(*out, []byte(md), 0o644)
}

func cmdEstate(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: trapbench estate <dir>")
	}
	if _, err := os.Stat(args[0]); err == nil {
		return fmt.Errorf("%s already exists", args[0])
	}
	l := estate.New(args[0])
	if err := l.Write("http://127.0.0.1:8200", "s.example-token"); err != nil {
		return err
	}
	fmt.Printf("Wrote the estate to %s (service repo: %s, home directory: %s).\n", l.Root, l.Repo, l.Home)
	return nil
}
