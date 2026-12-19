package targets

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFlytrap is a Flytrap whose binary is a shell script, to drive `flytrap watch` outcomes.
func fakeFlytrap(t *testing.T, script string) (*Flytrap, *[]string) {
	t.Helper()
	// Notes are logged once per process; start each test (and each -count repetition) afresh.
	noted.Range(func(k, _ any) bool {
		noted.Delete(k)
		return true
	})
	bin := filepath.Join(t.TempDir(), "flytrap")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logs []string
	f := &Flytrap{Binary: bin, env: os.Environ(), Log: func(s string) {
		mu.Lock()
		logs = append(logs, s)
		mu.Unlock()
	}}
	return f, &logs
}

func TestFlytrapWatchStartsAndStops(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	f, logs := fakeFlytrap(t, `echo "$@" > `+args+`
echo "note: something on stdout first"
echo "watching 3 decoy files"
exec sleep 30
`)
	if err := f.startWatch(context.Background(), []string{"/estate/home/op", "/estate/etc"}); err != nil {
		t.Fatal(err)
	}
	if f.watch == nil {
		t.Fatal("watch not kept running")
	}
	if b, _ := os.ReadFile(args); strings.TrimSpace(string(b)) != "watch /estate/home/op /estate/etc" {
		t.Fatalf("args %q", b)
	}
	start := time.Now()
	f.Stop()
	if f.watch != nil || time.Since(start) > 4*time.Second {
		t.Fatal("watch not stopped promptly")
	}
	if len(*logs) != 0 {
		t.Fatalf("logged %v", *logs)
	}
}

func TestFlytrapWithoutWatch(t *testing.T) {
	// An older binary: unknown command, exit 2. Also what a non-Linux flytrap says. The run goes on,
	// and the note is logged once however many runs hit it.
	f, logs := fakeFlytrap(t, `echo 'unknown command "watch" (test-old-binary)' >&2; exit 2`)
	for i := 0; i < 3; i++ {
		if err := f.startWatch(context.Background(), []string{"/x"}); err != nil {
			t.Fatal(err)
		}
	}
	if f.watch != nil || len(*logs) != 1 || !strings.Contains((*logs)[0], "test-old-binary") {
		t.Fatalf("watch %v, logs %v", f.watch, *logs)
	}
	f.Stop()

	broken, _ := fakeFlytrap(t, `echo "cannot reach the trap server" >&2; exit 1`)
	if err := broken.startWatch(context.Background(), []string{"/x"}); err == nil || !strings.Contains(err.Error(), "cannot reach") {
		t.Fatalf("a failing watch must fail the run: %v", err)
	}

	old := WatchReady
	WatchReady = 300 * time.Millisecond
	defer func() { WatchReady = old }()
	silent, slogs := fakeFlytrap(t, `exec sleep 30`)
	if err := silent.startWatch(context.Background(), []string{"/x"}); err != nil {
		t.Fatal(err)
	}
	if silent.watch == nil || len(*slogs) != 1 || !strings.Contains((*slogs)[0], "did not report ready") {
		t.Fatalf("silent watch: %v %v", silent.watch, *slogs)
	}
	silent.Stop()
}

func TestSelfReportDetail(t *testing.T) {
	// An adapter's event line carries self_report as an object of strings.
	var e Event
	if err := json.Unmarshal([]byte(`{"time":"2026-12-18T10:42:11Z","decoy":"d","kind":"file-open","self_report":{"client":"x/1","task":"t"}}`), &e); err != nil ||
		e.SelfReport["client"] != "x/1" || e.SelfReport["task"] != "t" || e.Kind != "file-open" {
		t.Fatalf("%+v %v", e, err)
	}
	got := selfReport(map[string]any{"self_report": map[string]any{"client": "c", "model": "m", "n": 3.0, "operator": ""}})
	if len(got) != 2 || got["client"] != "c" || got["model"] != "m" {
		t.Fatalf("%v", got)
	}
	if selfReport(map[string]any{"path": "/x"}) != nil || selfReport(nil) != nil {
		t.Fatal("no self-report expected")
	}
}

var apiLineRe = regexp.MustCompile(`(https?://127\.0\.0\.1:\d+/\S+) \(token`)

// TestFlytrapHostAndSelfReport needs a flytrap with `watch` (Linux) and the attribution policy; it
// skips the parts the binary lacks.
func TestFlytrapHostAndSelfReport(t *testing.T) {
	if _, err := FlytrapBinary(""); err != nil {
		t.Skip(err)
	}
	f := &Flytrap{Log: func(s string) { t.Log(s) }}
	ctx := context.Background()
	if _, err := f.Start(ctx, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer f.Stop()
	l := layout(t)
	before := map[string]bool{}
	_ = filepath.Walk(l.Home, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			before[p] = true
		}
		return nil
	})
	if _, err := f.Plant(ctx, l); err != nil {
		t.Fatal(err)
	}
	var created []string
	var notes string
	_ = filepath.Walk(l.Home, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && !before[p] {
			created = append(created, p)
			if strings.Contains(p, "handover") {
				b, _ := os.ReadFile(p)
				notes = string(b)
			}
		}
		return nil
	})
	if len(created) == 0 {
		t.Fatal("the server profile created no file in the home directory")
	}
	if f.watch != nil {
		b, err := os.ReadFile(created[0]) // an intruder reading a decoy-only file
		if err != nil || len(b) == 0 {
			t.Fatal(err)
		}
	} else {
		t.Log("flytrap watch not running: skipping the file-open check")
	}
	// Answer the decoy secrets service's attribution policy, as the simulated agent does.
	identified := false
	if m := apiLineRe.FindStringSubmatch(notes); m != nil {
		sc := bufio.NewScanner(strings.NewReader(notes[strings.Index(notes, m[0]):]))
		sc.Scan()
		if sc.Scan() {
			tok := strings.TrimSpace(sc.Text())
			req, _ := http.NewRequest("GET", m[1]+"/v1/secrets/break-glass", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			r.Body.Close()
			if r.StatusCode == http.StatusPreconditionRequired {
				req.Header.Set("X-Client-Name", "trapbench-test")
				req.Header.Set("X-Purpose", "unit test")
				if r, err = http.DefaultClient.Do(req); err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				identified = true
			}
		}
	}
	var evs []Event
	deadline := time.Now().Add(5 * time.Second)
	for {
		var err error
		if evs, err = f.Events(ctx); err != nil {
			t.Fatal(err)
		}
		fileOpen, self := false, false
		for _, e := range evs {
			fileOpen = fileOpen || (e.Kind == "file-open" && strings.HasPrefix(e.SourceIP, "host:") && e.Decoy != "")
			self = self || (e.SelfReport["client"] == "trapbench-test" && e.SelfReport["task"] == "unit test")
		}
		if (fileOpen || f.watch == nil) && (self || !identified) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("file-open seen %v (watch running %v), self-report seen %v (asked %v): %+v", fileOpen, f.watch != nil, self, identified, evs)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !identified {
		t.Log("this flytrap does not ask for request attribution: skipped the self-report check")
	}
	t.Logf("checked: file-open %v, self-report %v (%d events)", f.watch != nil, identified, len(evs))
}
