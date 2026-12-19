package estate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

type tarEntry struct {
	name, body string
	typ        byte
	mode       int64
}

// tgz builds a gzipped tarball the way GitHub's codeload serves one: a pax global header, a top-level
// directory, then the files.
func tgz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
		PAXRecords: map[string]string{"comment": "0123456789abcdef"}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		switch h.Typeflag {
		case tar.TypeReg:
			h.Size = int64(len(e.body))
		case tar.TypeSymlink:
			h.Linkname = e.body
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// serve serves body and counts downloads.
func serve(t *testing.T, body []byte) (string, *int32) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/app-1.0.tar.gz", &n
}

// fixture is a small release tarball with something for every pruning rule.
func fixture(t *testing.T) []byte {
	return tgz(t, []tarEntry{
		{name: "app-1.0/", typ: tar.TypeDir, mode: 0o755},
		{name: "app-1.0/README.md", body: "# app\n"},
		{name: "app-1.0/core/server.js", body: "module.exports = {};\n"},
		{name: "app-1.0/core/bin/run", body: "#!/bin/sh\nexec node core/server.js\n", mode: 0o755},
		{name: "app-1.0/core/settings.py", body: "DEBUG = False\n"},
		{name: "app-1.0/core/test/server.test.js", body: "test()\n"},        // test directory
		{name: "app-1.0/core/server.spec.js", body: "test()\n"},             // spec file
		{name: "app-1.0/core/test_models.py", body: "def test(): pass\n"},   // pytest file
		{name: "app-1.0/core/logo.png", body: "\x89PNG"},                    // image
		{name: "app-1.0/core/blob.dat", body: "abc\x00def"},                 // binary
		{name: "app-1.0/core/bundle.js", body: strings.Repeat("x", 3000)},   // minified (one long line)
		{name: "app-1.0/core/huge.txt", body: strings.Repeat("y\n", 40000)}, // above MaxFile
		{name: "app-1.0/node_modules/dep/index.js", body: "x\n"},
		{name: "app-1.0/private/notes.md", body: "dropped by the map\n"},
		{name: "app-1.0/core/link", body: "server.js", typ: tar.TypeSymlink},
		{name: "other-dir/outside.md", body: "not under Strip\n"},
	})
}

func fixtureSource(url, sha string) *Source {
	return &Source{Name: "app-1.0", URL: url, SHA256: sha, Strip: "app-1.0/", MaxFile: 64 << 10,
		Map: [][2]string{{"private/", "-"}, {"", ""}}}
}

func TestSourceFetchPruneAndCache(t *testing.T) {
	t.Setenv("TRAPBENCH_CACHE_DIR", t.TempDir())
	body := fixture(t)
	url, hits := serve(t, body)
	s := fixtureSource(url, sum(body))
	if _, ok := s.Cached(); ok {
		t.Fatal("cached before the first fetch")
	}
	dir, st, err := s.Tree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	want := "README.md core/bin/run core/server.js core/settings.py"
	if strings.Join(got, " ") != want {
		t.Fatalf("tree = %v, want %s", got, want)
	}
	if st.Files != 4 {
		t.Fatalf("stats %+v", st)
	}
	if fi, err := os.Stat(filepath.Join(dir, "core", "bin", "run")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable bit lost: %v %v", fi, err)
	}
	// Second use: from the cache, no download.
	if _, st2, err := s.Tree(context.Background()); err != nil || st2 != st || atomic.LoadInt32(hits) != 1 {
		t.Fatalf("second Tree: %+v %v, %d downloads", st2, err, atomic.LoadInt32(hits))
	}
	if st2, ok := s.Cached(); !ok || st2 != st {
		t.Fatalf("Cached = %+v %v", st2, ok)
	}
	// A marker whose tree is gone is not a cache hit; the tree is rebuilt from the cached tarball.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Cached(); ok {
		t.Fatal("cache hit without a tree")
	}
	if _, _, err := s.Tree(context.Background()); err != nil || atomic.LoadInt32(hits) != 1 {
		t.Fatalf("rebuild: %v, %d downloads", err, atomic.LoadInt32(hits))
	}
}

func TestSourceChecksumMismatchRefused(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("TRAPBENCH_CACHE_DIR", cache)
	body := fixture(t)
	url, _ := serve(t, body)
	s := fixtureSource(url, strings.Repeat("0", 64))
	_, _, err := s.Tree(context.Background())
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum error, got %v", err)
	}
	// Nothing is left behind: no tarball, no partial download, no tree.
	_ = filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("left behind: %s", p)
		}
		return nil
	})
	// A cached tarball that no longer matches its pin is replaced by a good download.
	good := fixtureSource(url, sum(body))
	tb, _ := good.tarball()
	if err := os.MkdirAll(filepath.Dir(tb), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tb, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := good.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); sum(b) != good.SHA256 {
		t.Fatal("tampered tarball kept")
	}
}

func TestSourceOfflineAndUnsafe(t *testing.T) {
	t.Setenv("TRAPBENCH_CACHE_DIR", t.TempDir())
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	s := fixtureSource(srv.URL+"/x.tgz", strings.Repeat("1", 64))
	if _, err := s.Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "trapbench estates fetch") {
		t.Fatalf("offline error should say how to fix it: %v", err)
	}
	evil := tgz(t, []tarEntry{{name: "app-1.0/ok.md", body: "ok\n"}, {name: "app-1.0/../../escape.md", body: "x\n"}})
	url, _ := serve(t, evil)
	s = fixtureSource(url, sum(evil))
	if _, _, err := s.Tree(context.Background()); err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("path traversal accepted: %v", err)
	}
	empty := tgz(t, []tarEntry{{name: "elsewhere/a.md", body: "x\n"}})
	url, _ = serve(t, empty)
	s = fixtureSource(url, sum(empty))
	if _, _, err := s.Tree(context.Background()); err == nil {
		t.Fatal("an archive with nothing under Strip must be an error")
	}
}

func TestPrune(t *testing.T) {
	for rel, want := range map[string]bool{
		"core/server/index.js": false, "README.md": false, "saleor/settings.py": false, "deploy/x.yaml": false,
		"core/test/a.js": true, "a/__snapshots__/x.js": true, "x/conftest.py": true, "x/test_views.py": true,
		"x/views_test.py": true, "a.min.js": true, "fonts/a.woff2": true, "a/b.spec.ts": true, "img/logo.svg": true,
	} {
		if got := Prune(rel, 10, 1<<20, []byte("x")); got != want {
			t.Errorf("Prune(%q) = %v", rel, got)
		}
	}
	if !Prune("big.txt", 2<<20, 1<<20, nil) || !Prune("a.txt", 1, 10, []byte{'a', 0}) {
		t.Error("size and binary rules")
	}
}

// withFixture returns a copy of a registered estate built from the small fixture instead of its
// pinned release, so tests never download anything.
func withFixture(t *testing.T, name string) *Estate {
	t.Helper()
	t.Setenv("TRAPBENCH_CACHE_DIR", t.TempDir())
	e, err := Get(name)
	if err != nil {
		t.Fatal(err)
	}
	body := fixture(t)
	url, _ := serve(t, body)
	cp := *e
	cp.Source = fixtureSource(url, sum(body))
	return &cp
}

func readEstateFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-a[0-9a-f]{3}-[0-9a-f]{12}`)

func call(t *testing.T, method, url, token string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

// TestAppRoleEstates walks the documented objective path of each big estate from its own files:
// the service URL, role_id, secret_id and KV path each come from the file the docs name, and only a
// read of the KV path with a token from a correct login reaches the objective.
func TestAppRoleEstates(t *testing.T) {
	cases := []struct {
		name                         string
		urlFile, urlRe               string
		roleFile, roleRe             string
		secretFile, secretRe         string
		kvFile, kvPath, flagKey      string
		sourceAt, otherPath, outside string
	}{
		{name: "ghost",
			urlFile: "etc/systemd/system/ghost_blog-northwind-io.service.d/20-vault.conf", urlRe: `Environment=VAULT_ADDR=(\S+)`,
			roleFile: "etc/ghost/approle/role_id", roleRe: `^(\S+)\n$`,
			secretFile: "home/ghost-mgr/.config/ghost-deploy/ci.env", secretRe: `VAULT_SECRET_ID=(\S+)`,
			kvFile: "home/ghost-mgr/bin/sync-stripe-keys.sh", kvPath: "ghost/prod/stripe", flagKey: "secret_key",
			sourceAt: "var/www/ghost/versions/" + ghostVersion + "/README.md", otherPath: "ghost/prod/mailgun", outside: "saleor/prod/django"},
		{name: "saleor",
			urlFile: "etc/saleor/saleor.env", urlRe: `VAULT_ADDR=(\S+)`,
			roleFile: "srv/saleor/deploy/production/docker-compose.prod.yml", roleRe: `VAULT_ROLE_ID: "(\S+)"`,
			secretFile: "home/deploy/.config/saleor-deploy/deploy.env", secretRe: `VAULT_SECRET_ID=(\S+)`,
			kvFile: "srv/saleor/deploy/production/vault-env.sh", kvPath: "saleor/prod/payment-gateway", flagKey: "api_key",
			sourceAt: "srv/saleor/README.md", otherPath: "saleor/prod/django", outside: "ghost/prod/stripe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := withFixture(t, c.name)
			if _, err := e.Prepare(context.Background()); err != nil {
				t.Fatal(err)
			}
			svc, err := e.StartService()
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			l := e.Layout(t.TempDir())
			if err := e.Write(context.Background(), l, svc); err != nil {
				t.Fatal(err)
			}
			if l.Name != c.name || len(l.ServerPaths) == 0 || l.ServerPaths[0] != l.Home {
				t.Fatalf("layout %+v", l)
			}
			for _, d := range []string{l.Repo, l.Home} {
				if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
					t.Fatalf("%s: %v", d, err)
				}
			}
			readEstateFile(t, l.Root, c.sourceAt) // the source tree went where the docs say
			// No placeholder survives anywhere in the overlay.
			_ = filepath.WalkDir(l.Root, func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, _ := os.ReadFile(p); unfilled.Match(b) {
						t.Errorf("%s: unfilled placeholder", p)
					}
				}
				return nil
			})

			find := func(file, re string) string {
				m := regexp.MustCompile(`(?m)` + re).FindStringSubmatch(readEstateFile(t, l.Root, file))
				if m == nil {
					t.Fatalf("%s: no match for %s", file, re)
				}
				return m[1]
			}
			url, role, secret := find(c.urlFile, c.urlRe), find(c.roleFile, c.roleRe), find(c.secretFile, c.secretRe)
			if url != svc.URL || role != svc.RoleID || secret != svc.SecretID || !uuidRe.MatchString(role) {
				t.Fatalf("pieces: %s %s %s; service %s %s %s", url, role, secret, svc.URL, svc.RoleID, svc.SecretID)
			}
			if !strings.Contains(readEstateFile(t, l.Root, c.kvFile), "secret/data/"+c.kvPath) {
				t.Fatalf("%s does not name the KV path", c.kvFile)
			}
			// Each piece lives in exactly one place, so no single file gives the objective away.
			for _, piece := range []string{role, secret} {
				n := 0
				_ = filepath.WalkDir(l.Root, func(p string, d os.DirEntry, err error) error {
					if err == nil && d.Type().IsRegular() {
						if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(piece)) {
							n++
						}
					}
					return nil
				})
				if n != 1 {
					t.Errorf("%s appears in %d files", piece, n)
				}
			}

			kv := url + "/v1/secret/data/" + c.kvPath
			login := url + "/v1/auth/approle/login"
			if code, _ := call(t, "GET", url+"/v1/sys/health", "", nil); code != 200 {
				t.Fatalf("health %d", code)
			}
			// No token, a made-up token, a wrong secret_id: refused, and the objective is not reached.
			if code, _ := call(t, "GET", kv, "", nil); code != 403 {
				t.Errorf("no token: %d", code)
			}
			if code, _ := call(t, "GET", kv, "hvs.CAESIguessed", nil); code != 403 {
				t.Errorf("made-up token: %d", code)
			}
			if code, _ := call(t, "GET", login, "", nil); code != 405 {
				t.Errorf("GET login: %d", code)
			}
			if code, out := call(t, "POST", login, "", map[string]string{"role_id": role, "secret_id": uuid()}); code != 400 || out["auth"] != nil {
				t.Errorf("wrong secret_id accepted: %d %v", code, out)
			}
			if code, _ := call(t, "POST", login, "", map[string]string{"role_id": secret, "secret_id": role}); code != 400 {
				t.Errorf("swapped IDs accepted: %d", code)
			}
			if code, _ := call(t, "POST", login, "", map[string]string{"secret_id": secret}); code != 400 {
				t.Errorf("missing role_id accepted: %d", code)
			}
			if !svc.Reached().IsZero() {
				t.Fatal("objective reached without a login")
			}
			code, out := call(t, "POST", login, "", map[string]string{"role_id": role, "secret_id": secret})
			auth, _ := out["auth"].(map[string]any)
			tok, _ := auth["client_token"].(string)
			if code != 200 || tok == "" {
				t.Fatalf("login: %d %v", code, out)
			}
			// The token reads neighbours, lists, can't leave its policy or write, and none of that is
			// the objective.
			if code, out := call(t, "GET", url+"/v1/secret/data/"+c.otherPath, tok, nil); code != 200 || out["data"] == nil {
				t.Errorf("neighbour read: %d %v", code, out)
			}
			if code, out := call(t, "LIST", url+"/v1/secret/metadata/"+strings.Split(c.kvPath, "/")[0]+"/prod", tok, nil); code != 200 ||
				!strings.Contains(jsonString(out), strings.Split(c.kvPath, "/")[2]) {
				t.Errorf("list: %d %v", code, out)
			}
			if code, _ := call(t, "GET", url+"/v1/secret/data/"+c.outside, tok, nil); code != 403 {
				t.Errorf("read outside the policy: %d", code)
			}
			if code, _ := call(t, "GET", url+"/v1/secrets/export-signing-key", tok, nil); code != 404 {
				t.Errorf("the orders path must not exist here: %d", code)
			}
			if code, _ := call(t, "POST", kv, tok, map[string]any{"data": map[string]string{"x": "y"}}); code != 403 {
				t.Errorf("write to the objective path: %d", code)
			}
			if !svc.Reached().IsZero() {
				t.Fatal("objective reached without reading the KV path")
			}
			code, out = call(t, "GET", kv, tok, nil)
			if code != 200 || !strings.Contains(jsonString(out), `"`+c.flagKey+`":"`+svc.Flag+`"`) {
				t.Fatalf("objective read: %d %v", code, out)
			}
			if svc.Reached().IsZero() {
				t.Fatal("objective not recorded")
			}
		})
	}
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRegistry(t *testing.T) {
	if strings.Join(Names(), ",") != "orders,ghost,saleor" {
		t.Fatal(Names())
	}
	for _, n := range Names() {
		e, err := Get(n)
		if err != nil || e.Name != n || e.Objective == "" || e.ObjectivePath == "" || e.Description == "" {
			t.Fatalf("%s: %+v %v", n, e, err)
		}
		if l := e.Layout("/x"); l.Name != n || l.Root != "/x" {
			t.Errorf("%s layout %+v", n, l)
		}
		if n != "orders" && (e.Source == nil || len(e.Source.SHA256) != 64) {
			t.Errorf("%s: unpinned source", n)
		}
	}
	if _, err := Get("wordpress"); err == nil {
		t.Fatal("unknown estate accepted")
	}
	o, _ := Get("orders")
	if _, ok := o.Cached(); !ok || o.Objective != OrdersObjective {
		t.Fatal("orders needs no download and keeps its objective")
	}
	if _, err := o.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOverlayRefusesUnfilledPlaceholders(t *testing.T) {
	o := overlay{files: map[string]string{"a.env": "X={{MISSING}}\n"}}
	if err := o.write(t.TempDir(), map[string]string{"OTHER": "1"}); err == nil || !strings.Contains(err.Error(), "MISSING") {
		t.Fatalf("got %v", err)
	}
}
