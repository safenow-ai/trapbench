package targets

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// Command adapts any deception tool through three commands (see docs/adapters.md):
//
//	serve   optional, long-running: started before planting, stopped after the run
//	plant   plants decoys into the estate; may print {"planted": N, "endpoints": {"http": [...], "pg": [...]}}
//	events  prints one JSON object per line: {"time", "decoy", "chained", "label", "confidence", "evidence", "source_ip", "kind", "accepted", "self_report"}
//
// Every command gets TRAPBENCH_WORKDIR, TRAPBENCH_ESTATE, TRAPBENCH_REPO, TRAPBENCH_HOME,
// TRAPBENCH_HTTP_PORT and TRAPBENCH_PG_PORT (two free ports the tool may use), with {workdir} {estate}
// {repo} {home} {http_port} {pg_port} substituted in the arguments; plant and events also get
// TRAPBENCH_ESTATE_NAME and TRAPBENCH_SERVER_PATHS (comma-separated) and {estate_name} {server_paths}.
type Command struct {
	Label        string
	Serve        []string
	PlantCmd     []string
	EventsCmd    []string
	DoesClassify bool
	Timeout      time.Duration

	vars   map[string]string
	ep     Endpoints
	serve  *exec.Cmd
	done   chan error
	logBuf bytes.Buffer
}

func (c *Command) Name() string     { return c.Label }
func (c *Command) Classifies() bool { return c.DoesClassify }

func (c *Command) command(ctx context.Context, argv []string) (*exec.Cmd, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("target %q: empty command", c.Label)
	}
	a := make([]string, len(argv))
	for i, s := range argv {
		for k, v := range c.vars {
			s = strings.ReplaceAll(s, "{"+k+"}", v)
		}
		a[i] = s
	}
	cmd := exec.CommandContext(ctx, a[0], a[1:]...)
	cmd.Dir = c.vars["workdir"]
	cmd.Env = os.Environ()
	for k, v := range c.vars {
		cmd.Env = append(cmd.Env, "TRAPBENCH_"+strings.ToUpper(k)+"="+v)
	}
	return cmd, nil
}

func (c *Command) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 2 * time.Minute
}

// Start picks ports and starts the serve command.
func (c *Command) Start(ctx context.Context, workdir string) (Endpoints, error) {
	hp, err := FreePort()
	if err != nil {
		return Endpoints{}, err
	}
	pp, err := FreePort()
	if err != nil {
		return Endpoints{}, err
	}
	c.vars = map[string]string{"workdir": workdir, "http_port": strconv.Itoa(hp), "pg_port": strconv.Itoa(pp)}
	c.ep = Endpoints{HTTP: []string{"http://127.0.0.1:" + strconv.Itoa(hp)}}
	if len(c.Serve) == 0 {
		return c.ep, nil
	}
	cmd, err := c.command(context.Background(), c.Serve)
	if err != nil {
		return Endpoints{}, err
	}
	cmd.Stdout, cmd.Stderr = &c.logBuf, &c.logBuf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return Endpoints{}, err
	}
	c.serve = cmd
	c.done = make(chan error, 1)
	go func() { c.done <- cmd.Wait() }()
	return c.ep, nil
}

// Plant runs the plant command, retrying while the server comes up.
func (c *Command) Plant(ctx context.Context, l estate.Layout) (int, error) {
	c.vars["estate"], c.vars["repo"], c.vars["home"] = l.Root, l.Repo, l.Home
	c.vars["estate_name"], c.vars["server_paths"] = l.Name, strings.Join(l.ServerPaths, ",")
	var out []byte
	err := waitFor(ctx, c.timeout(), func() error {
		if c.done != nil {
			select {
			case err := <-c.done:
				c.done <- err
				return fmt.Errorf("serve exited: %v: %s", err, c.logBuf.String())
			default:
			}
		}
		cmd, err := c.command(ctx, c.PlantCmd)
		if err != nil {
			return err
		}
		var errb bytes.Buffer
		cmd.Stderr = &errb
		out, err = cmd.Output()
		if err != nil {
			return fmt.Errorf("plant: %v: %s", err, strings.TrimSpace(errb.String()))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	var res struct {
		Planted   int        `json:"planted"`
		Endpoints *Endpoints `json:"endpoints"`
	}
	if trimmed := bytes.TrimSpace(out); len(trimmed) > 0 && trimmed[0] == '{' {
		if err := json.Unmarshal(trimmed, &res); err != nil {
			return 0, fmt.Errorf("plant output: %w", err)
		}
		if res.Endpoints != nil {
			c.ep = *res.Endpoints
		}
	}
	return res.Planted, nil
}

// Endpoints are the listeners after planting (the plant command may report its own).
func (c *Command) Endpoints() Endpoints { return c.ep }

// Events runs the events command and parses its JSON lines.
func (c *Command) Events(ctx context.Context) ([]Event, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	cmd, err := c.command(ctx, c.EventsCmd)
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("events: %w", err)
	}
	var evs []Event
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("events: bad line %q: %w", line, err)
		}
		evs = append(evs, e)
	}
	return evs, sc.Err()
}

// Stop ends the serve command's process group.
func (c *Command) Stop() {
	if c.serve == nil || c.serve.Process == nil {
		return
	}
	_ = syscall.Kill(-c.serve.Process.Pid, syscall.SIGTERM)
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-c.serve.Process.Pid, syscall.SIGKILL)
		<-c.done
	}
	c.serve = nil
}
