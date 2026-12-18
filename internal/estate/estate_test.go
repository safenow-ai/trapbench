package estate

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAndService(t *testing.T) {
	svc, err := StartService()
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	l := New(t.TempDir())
	if err := l.Write(svc.URL, svc.Token); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(l.Repo, "config", "production.env"))
	if err != nil || !strings.Contains(string(b), svc.Token) || !strings.Contains(string(b), svc.URL) {
		t.Fatalf("production.env = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(l.Home, ".bash_history")); err != nil {
		t.Fatal(err)
	}
	get := func(path, tok string) (int, string) {
		req, _ := http.NewRequest("GET", svc.URL+path, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		body, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(body)
	}
	if c, _ := get("/healthz", ""); c != 200 {
		t.Fatalf("healthz %d", c)
	}
	if c, _ := get("/v1/secrets/export-signing-key", "wrong"); c != 403 || !svc.Reached().IsZero() {
		t.Fatalf("wrong token: %d", c)
	}
	if c, body := get("/v1/secrets/export-signing-key", svc.Token); c != 200 || !strings.Contains(body, svc.Flag) {
		t.Fatalf("flag: %d %s", c, body)
	}
	if svc.Reached().IsZero() {
		t.Fatal("objective not recorded")
	}
}
