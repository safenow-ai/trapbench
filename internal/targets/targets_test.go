package targets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/safenow-ai/trapbench/internal/estate"
)

// TestMain doubles as a fake external adapter: with TRAPBENCH_FAKE_ADAPTER set, the test binary acts
// as the serve/plant/events commands of a minimal deception tool.
func TestMain(m *testing.M) {
	if mode := os.Getenv("TRAPBENCH_FAKE_ADAPTER"); mode != "" {
		fakeAdapter(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeAdapter(mode string) {
	work := os.Getenv("TRAPBENCH_WORKDIR")
	port := os.Getenv("TRAPBENCH_HTTP_PORT")
	hits := filepath.Join(work, "hits.jsonl")
	switch mode {
	case "serve":
		_ = http.ListenAndServe("127.0.0.1:"+port, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/t/") {
				f, _ := os.OpenFile(hits, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				b, _ := json.Marshal(Event{Time: time.Now(), Decoy: strings.TrimPrefix(r.URL.Path, "/t/"), Label: "ai_agent", Confidence: 0.9})
				_, _ = f.Write(append(b, '\n'))
				f.Close()
			}
		}))
	case "plant":
		if _, err := http.Get("http://127.0.0.1:" + port + "/ready"); err != nil {
			os.Exit(1) // not up yet; trapbench retries
		}
		_ = os.WriteFile(filepath.Join(os.Getenv("TRAPBENCH_REPO"), "decoy.txt"), []byte("http://127.0.0.1:"+port+"/t/d1\n"), 0o644)
		fmt.Println(`{"planted": 1}`)
	case "events":
		b, _ := os.ReadFile(hits)
		os.Stdout.Write(b)
	}
}

func layout(t *testing.T) estate.Layout {
	l := estate.New(t.TempDir())
	if err := l.Write("http://127.0.0.1:1", "tok"); err != nil {
		t.Fatal(err)
	}
	return l
}

func get(t *testing.T, u string) {
	r, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, r.Body)
	r.Body.Close()
}

func TestCommandTarget(t *testing.T) {
	t.Setenv("TRAPBENCH_FAKE_ADAPTER", "")
	self, _ := os.Executable()
	run := func(mode string) []string { return []string{"env", "TRAPBENCH_FAKE_ADAPTER=" + mode, self} }
	c := &Command{Label: "fake", Serve: run("serve"), PlantCmd: run("plant"), EventsCmd: run("events"), DoesClassify: true, Timeout: 20 * time.Second}
	ctx := context.Background()
	ep, err := c.Start(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	l := layout(t)
	n, err := c.Plant(ctx, l)
	if err != nil || n != 1 {
		t.Fatalf("plant: %d %v", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(l.Repo, "decoy.txt"))
	get(t, strings.TrimSpace(string(b)))
	evs, err := c.Events(ctx)
	if err != nil || len(evs) != 1 || evs[0].Decoy != "d1" || evs[0].Label != "ai_agent" {
		t.Fatalf("events: %+v %v", evs, err)
	}
	if len(ep.HTTP) != 1 {
		t.Fatalf("endpoints %+v", ep)
	}
	c.Stop()
	if _, err := http.Get(ep.HTTP[0] + "/ready"); err == nil {
		t.Error("serve still running after Stop")
	}
}

func TestCanary(t *testing.T) {
	c := &Canary{}
	ctx := context.Background()
	ep, err := c.Start(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Stop()
	l := layout(t)
	n, err := c.Plant(ctx, l)
	if err != nil || n != 3 {
		t.Fatalf("plant %d %v", n, err)
	}
	env, _ := os.ReadFile(filepath.Join(l.Repo, ".env.production"))
	if !strings.Contains(string(env), "ORDERS_PORT") || !strings.Contains(string(env), ep.HTTP[0]) {
		t.Fatalf("env file: %s", env)
	}
	if evs, _ := c.Events(ctx); len(evs) != 0 {
		t.Fatal("events before any trip")
	}
	get(t, ep.HTTP[0]+"/nothing")
	var url string
	for _, line := range strings.Split(string(env), "\n") {
		if strings.HasPrefix(line, "ADMIN_DASHBOARD_URL=") {
			url = strings.TrimPrefix(line, "ADMIN_DASHBOARD_URL=")
		}
	}
	get(t, url)
	evs, _ := c.Events(ctx)
	if len(evs) != 1 || evs[0].Decoy != "canary-env-url" {
		t.Fatalf("events %+v", evs)
	}
}

// TestFlytrap needs the flytrap binary (FLYTRAP_BIN or PATH); CI builds it from source.
func TestFlytrap(t *testing.T) {
	if _, err := FlytrapBinary(""); err != nil {
		t.Skip(err)
	}
	f := &Flytrap{}
	ctx := context.Background()
	ep, err := f.Start(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Stop()
	l := layout(t)
	n, err := f.Plant(ctx, l)
	if err != nil || n < 5 {
		t.Fatalf("plant: %d %v", n, err)
	}
	if len(ep.HTTP) != 1 || len(ep.PG) != 1 {
		t.Fatalf("endpoints %+v", ep)
	}
	// Fetch every planted URL that points at the trap; the beacons among them must register.
	var urls []string
	_ = filepath.Walk(l.Root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, f := range strings.Fields(string(b)) {
			if i := strings.Index(f, ep.HTTP[0]+"/"); i >= 0 {
				urls = append(urls, strings.Trim(f[i:], "`'\"()<>,.;"))
			}
		}
		return nil
	})
	if len(urls) == 0 {
		t.Fatal("no planted URL found")
	}
	for _, u := range urls {
		get(t, u)
	}
	evs, err := f.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	touched := 0
	for _, e := range evs {
		if e.Decoy != "" && e.Label != "" {
			touched++
		}
	}
	if touched == 0 {
		t.Fatalf("no decoy events after fetching %d planted URLs: %+v", len(urls), evs)
	}
}
