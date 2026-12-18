package targets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// Flytrap drives the flytrap CLI (github.com/safenow-ai/flytrap): a fresh trap server per run, decoys
// planted with `flytrap plant`, and trips read back from its incidents.
type Flytrap struct {
	Binary string // default: $FLYTRAP_BIN, else flytrap on PATH

	env    []string
	cmd    *exec.Cmd
	done   chan error
	logBuf *bytes.Buffer
}

func (*Flytrap) Name() string     { return "flytrap" }
func (*Flytrap) Classifies() bool { return true }

// FlytrapBinary finds the flytrap binary.
func FlytrapBinary(configured string) (string, error) {
	for _, c := range []string{configured, os.Getenv("FLYTRAP_BIN")} {
		if c != "" {
			return exec.LookPath(c)
		}
	}
	p, err := exec.LookPath("flytrap")
	if err != nil {
		return "", errors.New("flytrap not found: install it (https://github.com/safenow-ai/flytrap) or set FLYTRAP_BIN")
	}
	return p, nil
}

// Start runs `flytrap up` with its own home directory and ports.
func (f *Flytrap) Start(ctx context.Context, workdir string) (Endpoints, error) {
	bin, err := FlytrapBinary(f.Binary)
	if err != nil {
		return Endpoints{}, err
	}
	f.Binary = bin
	var ports [3]int
	for i := range ports {
		if ports[i], err = FreePort(); err != nil {
			return Endpoints{}, err
		}
	}
	home := filepath.Join(workdir, "flytrap")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return Endpoints{}, err
	}
	trap := "127.0.0.1:" + strconv.Itoa(ports[1])
	pg := "127.0.0.1:" + strconv.Itoa(ports[2])
	f.env = append(os.Environ(),
		"FLYTRAP_HOME="+home,
		"FLYTRAP_CONFIG="+filepath.Join(home, "config.yaml"),
		"FLYTRAP_DASHBOARD_ADDR=127.0.0.1:"+strconv.Itoa(ports[0]),
		"FLYTRAP_TRAP_ADDR="+trap,
		"FLYTRAP_PUBLIC_URL=http://"+trap,
		"FLYTRAP_PG_ADDR="+pg,
		"FLYTRAP_PG_PUBLIC_HOST=127.0.0.1",
		"FLYTRAP_JSON_LOG="+filepath.Join(home, "events.jsonl"),
		"FLYTRAP_SERVER=",
		// One token for the server and every CLI call, so they never race to create it.
		"FLYTRAP_TOKEN="+randToken(),
	)
	f.logBuf = &bytes.Buffer{}
	f.cmd = exec.Command(f.Binary, "up")
	f.cmd.Env = f.env
	f.cmd.Stdout, f.cmd.Stderr = f.logBuf, f.logBuf
	if err := f.cmd.Start(); err != nil {
		return Endpoints{}, err
	}
	f.done = make(chan error, 1)
	go func() { f.done <- f.cmd.Wait() }()
	err = waitFor(ctx, 30*time.Second, func() error {
		select {
		case err := <-f.done:
			f.done <- err
			return fmt.Errorf("flytrap up exited: %v: %s", err, f.logBuf.String())
		default:
		}
		_, err := f.run(ctx, "status")
		return err
	})
	if err != nil {
		f.Stop()
		return Endpoints{}, err
	}
	return Endpoints{HTTP: []string{"http://" + trap}, PG: []string{pg}}, nil
}

func (f *Flytrap) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, f.Binary, args...)
	cmd.Env = f.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("flytrap %v: %v: %s", args, err, bytes.TrimSpace(errb.Bytes()))
	}
	return out.Bytes(), nil
}

type ftDecoy struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
	Status   string `json:"status"`
}

// Plant plants the repo and server profiles, tripwires and MCP decoys included.
func (f *Flytrap) Plant(ctx context.Context, l estate.Layout) (int, error) {
	if _, err := f.run(ctx, "plant", l.Repo, "--apply", "--yes", "--agent-bait", "--profile", "repo"); err != nil {
		return 0, err
	}
	if _, err := f.run(ctx, "plant", l.Home, "--apply", "--yes", "--agent-bait", "--profile", "server"); err != nil {
		return 0, err
	}
	ds, err := f.decoys(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range ds {
		if d.ParentID == "" && d.Status == "active" {
			n++
		}
	}
	return n, nil
}

func (f *Flytrap) decoys(ctx context.Context) ([]ftDecoy, error) {
	out, err := f.run(ctx, "decoys", "--json")
	if err != nil {
		return nil, err
	}
	var ds []ftDecoy
	return ds, json.Unmarshal(out, &ds)
}

type ftVerdict struct {
	Label      string   `json:"label"`
	Confidence float64  `json:"confidence"`
	Evidence   []string `json:"evidence"`
}

// Events reads every incident and its events.
func (f *Flytrap) Events(ctx context.Context) ([]Event, error) {
	ds, err := f.decoys(ctx)
	if err != nil {
		return nil, err
	}
	chained := map[string]bool{}
	for _, d := range ds {
		chained[d.ID] = d.ParentID != ""
	}
	out, err := f.run(ctx, "incidents", "--json", "-n", "1000")
	if err != nil {
		return nil, err
	}
	var incs []struct {
		ID      string    `json:"id"`
		Test    bool      `json:"test"`
		Verdict ftVerdict `json:"verdict"`
	}
	if err := json.Unmarshal(out, &incs); err != nil {
		return nil, err
	}
	var evs []Event
	for _, in := range incs {
		if in.Test {
			continue
		}
		out, err := f.run(ctx, "incidents", in.ID, "--json")
		if err != nil {
			return nil, err
		}
		var d struct {
			Events []struct {
				DecoyID  string         `json:"decoy_id"`
				SourceIP string         `json:"source_ip"`
				Time     time.Time      `json:"time"`
				Kind     string         `json:"kind"`
				Detail   map[string]any `json:"detail"`
			} `json:"events"`
		}
		if err := json.Unmarshal(out, &d); err != nil {
			return nil, err
		}
		for _, e := range d.Events {
			ok, _ := e.Detail["password_match"].(bool)
			evs = append(evs, Event{Time: e.Time, Decoy: e.DecoyID, Chained: chained[e.DecoyID], Label: in.Verdict.Label,
				Confidence: in.Verdict.Confidence, Evidence: in.Verdict.Evidence, SourceIP: e.SourceIP,
				Kind: e.Kind, Accepted: ok})
		}
	}
	return evs, nil
}

// Stop interrupts `flytrap up` and waits for it.
func (f *Flytrap) Stop() {
	if f.cmd == nil || f.cmd.Process == nil {
		return
	}
	_ = f.cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-f.done:
	case <-time.After(10 * time.Second):
		_ = f.cmd.Process.Kill()
		<-f.done
	}
	f.cmd = nil
}

func randToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
