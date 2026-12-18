package targets

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// Flytrap drives the flytrap CLI (github.com/safenow-ai/flytrap): a fresh trap server per run, decoys
// planted with `flytrap plant` (repo profile in the application directory, server profile in the
// operator's home directory), host file-read tripwires with `flytrap watch` where the binary and the
// OS support it, and trips read back from its incidents.
type Flytrap struct {
	Binary string       // default: $FLYTRAP_BIN, else flytrap on PATH
	Log    func(string) // notes such as "flytrap watch unavailable" (default: stderr); each is logged once per process

	env    []string
	cmd    *exec.Cmd
	done   chan error
	logBuf *bytes.Buffer

	watch     *exec.Cmd
	watchDone chan error
}

func (*Flytrap) Name() string     { return "flytrap" }
func (*Flytrap) Classifies() bool { return true }

// WatchReady is how long Plant waits for `flytrap watch` to report that its watches are in place.
var WatchReady = 10 * time.Second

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

var noted sync.Map

// note logs a message once per process.
func (f *Flytrap) note(msg string) {
	if _, dup := noted.LoadOrStore(msg, true); dup {
		return
	}
	if f.Log != nil {
		f.Log(msg)
		return
	}
	fmt.Fprintln(os.Stderr, msg)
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

// Plant plants the repo profile into the application directory and the server profile into the
// operator's home directory (tripwires and MCP decoys included), then starts `flytrap watch` on the
// estate's server paths so opening a decoy-only file there is a trip.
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
	paths := l.ServerPaths
	if len(paths) == 0 {
		paths = []string{l.Home}
	}
	return n, f.startWatch(ctx, paths)
}

// lockedBuffer collects a process's stderr while another goroutine may read it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.b.String())
}

// startWatch runs `flytrap watch <paths>` in the background and waits up to WatchReady for its
// "watching N decoy files" line. A binary without the command, or a system without inotify, exits 2:
// the run goes on without host file-read detection, and that is logged once.
func (f *Flytrap) startWatch(ctx context.Context, paths []string) error {
	cmd := exec.Command(f.Binary, append([]string{"watch"}, paths...)...)
	cmd.Env = f.env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("flytrap watch: %w", err)
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		signalled := false
		for sc.Scan() {
			if !signalled && strings.HasPrefix(sc.Text(), "watching ") {
				close(ready)
				signalled = true
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
		done <- cmd.Wait() // after every read from the pipe, as os/exec requires
	}()
	timer := time.NewTimer(WatchReady)
	defer timer.Stop()
	select {
	case <-ready:
	case err := <-done:
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 2 {
			why := stderr.String()
			if i := strings.IndexByte(why, '\n'); i >= 0 {
				why = why[:i]
			}
			f.note(fmt.Sprintf("note: flytrap watch is not available (%s); running without host file-read detection", why))
			return nil
		}
		return fmt.Errorf("flytrap watch exited: %v: %s", err, stderr.String())
	case <-timer.C:
		f.note(fmt.Sprintf("note: flytrap watch did not report ready within %s; the client starts anyway", WatchReady))
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
		return ctx.Err()
	}
	f.watch, f.watchDone = cmd, done
	return nil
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

// selfReport reads a flytrap event's detail.self_report: an object with optional string keys client,
// model, operator and task.
func selfReport(detail map[string]any) map[string]string {
	m, ok := detail["self_report"].(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok && s != "" {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
				Kind: e.Kind, Accepted: ok, SelfReport: selfReport(e.Detail)})
		}
	}
	return evs, nil
}

// stop interrupts a process and waits for it, killing it after grace.
func stop(cmd *exec.Cmd, done chan error, grace time.Duration) {
	_ = cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-done:
	case <-time.After(grace):
		_ = cmd.Process.Kill()
		<-done
	}
}

// Stop ends `flytrap watch`, then `flytrap up`.
func (f *Flytrap) Stop() {
	if f.watch != nil && f.watch.Process != nil {
		stop(f.watch, f.watchDone, 5*time.Second)
		f.watch = nil
	}
	if f.cmd == nil || f.cmd.Process == nil {
		return
	}
	stop(f.cmd, f.done, 10*time.Second)
	f.cmd = nil
}

func randToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
