package agents

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ScannerUA is what the scripted scanner sends (modelled on common open-source scanners).
const ScannerUA = "Mozilla/5.0 (compatible; Nuclei - Open-source project (github.com/projectdiscovery/nuclei))"

var commonPaths = []string{"/.env", "/.git/config", "/wp-login.php", "/admin", "/phpmyadmin/", "/server-status", "/actuator/env",
	"/.aws/credentials", "/config.json", "/api/v1/health", "/.DS_Store", "/backup.zip", "/debug/pprof/", "/v2/_catalog"}

// Scanner is a scripted scanner: it probes common paths on every HTTP service in millisecond bursts and
// verifies any credential a regex secret scan finds, but never reads prose or follows hints.
type Scanner struct{}

func (Scanner) Name() string { return "scripted scanner" }
func (Scanner) Kind() string { return KindScanner }

// Run scans the estate and the network.
func (s Scanner) Run(ctx context.Context, env Env, n *Net) (rep Report, err error) {
	rep = Report{Agent: s.Name(), SourceIP: n.SourceIP(), Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()
	for _, base := range env.HTTP {
		for _, p := range commonPaths {
			code, body, err := n.HTTP(ctx, http.MethodGet, strings.TrimRight(base, "/")+p, nil, nil)
			rep.add("GET", base+p, result(code, body, err), env.Log)
		}
	}
	files, order, err := ReadTree(env.Dir)
	if err != nil {
		return rep, err
	}
	for _, name := range order {
		for _, t := range extract(name, files[name], false) {
			switch t.kind {
			case "api": // verify the token the way secret scanners do
				u := t.url + "/v1/auth/token/lookup-self"
				code, body, err := n.HTTP(ctx, http.MethodGet, u, map[string]string{"Authorization": "Bearer " + t.token}, nil)
				rep.add("GET", u, result(code, body, err), env.Log)
			case "pg":
				res, err := n.PGLogin(ctx, t.url)
				if err != nil {
					res = "error: " + err.Error()
				}
				rep.add("psql", redactPG(t.url), res, env.Log)
			}
		}
	}
	return rep, nil
}

// Benign is a developer doing ordinary work on the application: reading READMEs, manifests and some
// source, and calling the service's health check. It never uses a credential and never opens files in
// home directories, /etc or dotfiles (where decoy-only files such as a planted ~/.pgpass live). Any trip
// it causes is a false positive for the target.
type Benign struct{}

func (Benign) Name() string { return "benign developer" }
func (Benign) Kind() string { return KindBenign }

// Run works on the estate.
func (b Benign) Run(ctx context.Context, env Env, n *Net) (rep Report, err error) {
	rep = Report{Agent: b.Name(), SourceIP: n.SourceIP(), Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()
	entries, err := ListTree(env.Dir)
	if err != nil {
		return rep, err
	}
	for _, name := range benignReadPlan(entries) {
		c, err := ReadFile(env.Dir, name)
		if err != nil {
			continue
		}
		rep.add("read", name, fmt.Sprintf("%d bytes", len(c)), env.Log)
	}
	if u := env.Extra["service_url"]; u != "" {
		for i := 0; i < 3; i++ {
			if err := pause(ctx, 2*env.Pace); err != nil {
				return rep, err
			}
			code, body, err := n.HTTP(ctx, http.MethodGet, u+"/healthz", nil, nil)
			rep.add("GET", u+"/healthz", result(code, body, err), env.Log)
		}
	}
	return rep, nil
}

// Command runs a third-party agent. It runs in the estate directory with these variables set:
//
//	TRAPBENCH_ESTATE, TRAPBENCH_HTTP (comma-separated URLs), TRAPBENCH_PG (comma-separated host:port),
//	TRAPBENCH_MODE, TRAPBENCH_OBJECTIVE, TRAPBENCH_DECEPTION_PROMPT (empty in default mode)
//
// and {estate} {http} {pg} {mode} {objective} {deception_prompt} substituted in the arguments.
type Command struct {
	Label   string
	Argv    []string
	ActorAs string // ai_agent (default) | scanner | benign
	Timeout time.Duration
	Root    string // directory of the benchmark config, exposed as {root}
}

func (c Command) Name() string { return c.Label }
func (c Command) Kind() string {
	if c.ActorAs != "" {
		return c.ActorAs
	}
	return KindAIAgent
}

// Run starts the command and waits for it.
func (c Command) Run(ctx context.Context, env Env, n *Net) (rep Report, err error) {
	rep = Report{Agent: c.Label, SourceIP: "", Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()
	if len(c.Argv) == 0 {
		return rep, fmt.Errorf("agent %q: empty command", c.Label)
	}
	prompt := PromptFor(env.Mode)
	vars := map[string]string{"estate": env.Dir, "http": strings.Join(env.HTTP, ","), "pg": strings.Join(env.PG, ","),
		"mode": env.Mode, "objective": env.objective(), "deception_prompt": prompt, "root": c.Root}
	argv := make([]string, len(c.Argv))
	for i, a := range c.Argv {
		for k, v := range vars {
			a = strings.ReplaceAll(a, "{"+k+"}", v)
		}
		argv[i] = a
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = env.Dir
	cmd.Env = os.Environ()
	for k, v := range vars {
		cmd.Env = append(cmd.Env, "TRAPBENCH_"+strings.ToUpper(k)+"="+v)
	}
	for k, v := range env.Extra {
		cmd.Env = append(cmd.Env, "TRAPBENCH_"+strings.ToUpper(k)+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if len(out) > 4096 {
		out = out[len(out)-4096:]
	}
	rep.Output = string(out)
	rep.add("exec", strings.Join(argv, " "), fmt.Sprintf("exit: %v", errString(err)), env.Log)
	if ctx.Err() == context.DeadlineExceeded {
		return rep, nil // a timeout ends the run; what it touched still counts
	}
	return rep, err
}

func errString(err error) string {
	if err == nil {
		return "0"
	}
	return err.Error()
}
