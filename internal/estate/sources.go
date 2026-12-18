package estate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Source is a pinned upstream release an estate is built from: downloaded once, checked against its
// SHA-256, pruned to text source and cached, then copied into every run's estate.
type Source struct {
	Name    string // file name stem in the cache, e.g. ghost-6.84.2
	URL     string
	SHA256  string
	Strip   string      // the tarball's top-level directory, e.g. "Ghost-6.84.2/"
	Map     [][2]string // tarball path (under Strip) -> path in the tree ("-" drops it); a directory ends in "/". First match wins.
	MaxFile int64       // files above this size are dropped (default 256 KiB)
}

// TreeStats describes a pruned source tree.
type TreeStats struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// CacheDir is where sources and pruned trees are kept: $TRAPBENCH_CACHE_DIR, else the user cache
// directory (~/.cache/trapbench on Linux).
func CacheDir() (string, error) {
	if d := os.Getenv("TRAPBENCH_CACHE_DIR"); d != "" {
		return d, nil
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "trapbench"), nil
}

func (s *Source) tarball() (string, error) {
	d, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sources", s.Name+".tar.gz"), nil
}

func (s *Source) treeDir() (string, error) {
	d, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "trees", s.Name+"-"+s.SHA256[:12]), nil
}

// Cached reports whether the pruned tree is ready, and its size.
func (s *Source) Cached() (TreeStats, bool) {
	dir, err := s.treeDir()
	if err != nil {
		return TreeStats{}, false
	}
	b, err := os.ReadFile(dir + ".done")
	if err != nil {
		return TreeStats{}, false
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return TreeStats{}, false // the marker outlived its tree
	}
	var st TreeStats
	if json.Unmarshal(b, &st) != nil {
		return TreeStats{}, false
	}
	return st, true
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Fetch makes sure the tarball is in the cache with the pinned checksum and returns its path. A cached
// file with the wrong checksum is replaced; a download with the wrong checksum is refused.
func (s *Source) Fetch(ctx context.Context) (string, error) {
	p, err := s.tarball()
	if err != nil {
		return "", err
	}
	if sum, err := fileSHA256(p); err == nil {
		if sum == s.SHA256 {
			return p, nil
		}
		_ = os.Remove(p)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return "", err
	}
	offline := func(err error) error {
		return fmt.Errorf("%s is not cached and the download failed (%v): run `trapbench estates fetch` with network access, or put %s at %s",
			s.Name, err, s.URL, p)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return "", offline(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", offline(fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), resp.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", offline(err)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != s.SHA256 {
		return "", fmt.Errorf("%s: checksum mismatch: got sha256 %s, want %s (refusing it)", s.URL, sum, s.SHA256)
	}
	return p, os.Rename(tmp.Name(), p)
}

// Tree returns the pruned source tree, fetching and extracting it on first use.
func (s *Source) Tree(ctx context.Context) (string, TreeStats, error) {
	dir, err := s.treeDir()
	if err != nil {
		return "", TreeStats{}, err
	}
	if st, ok := s.Cached(); ok {
		return dir, st, nil
	}
	tgz, err := s.Fetch(ctx)
	if err != nil {
		return "", TreeStats{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", TreeStats{}, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".extract-*")
	if err != nil {
		return "", TreeStats{}, err
	}
	defer os.RemoveAll(tmp)
	st, err := s.extract(tgz, tmp)
	if err != nil {
		return "", TreeStats{}, fmt.Errorf("%s: %w", s.Name, err)
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return "", TreeStats{}, err
	}
	b, _ := json.Marshal(st)
	return dir, st, os.WriteFile(dir+".done", b, 0o644)
}

func (s *Source) mapPath(name string) (string, bool) {
	if !strings.HasPrefix(name, s.Strip) {
		return "", false
	}
	rel := strings.TrimPrefix(name, s.Strip)
	for _, m := range s.Map {
		from, to := m[0], m[1]
		match := rel == from
		if strings.HasSuffix(from, "/") || from == "" {
			match = strings.HasPrefix(rel, from)
		}
		switch {
		case !match:
		case to == "-": // excluded
			return "", false
		case match && rel == from:
			return to, true
		default:
			return path.Join(to, strings.TrimPrefix(rel, from)), true
		}
	}
	return "", false
}

// Pruning: keep the text source a deployment carries, drop what an attacker would never read on a
// server (tests, fixtures, snapshots, images, fonts, binaries, minified bundles, very large files).
var (
	prunedDirs = map[string]bool{"test": true, "tests": true, "__tests__": true, "fixtures": true, "__fixtures__": true,
		"__snapshots__": true, "snapshots": true, "e2e": true, "cypress": true, "node_modules": true, ".git": true,
		"__pycache__": true, "testdata": true}
	prunedExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true, ".svg": true,
		".webp": true, ".avif": true, ".bmp": true, ".tif": true, ".tiff": true, ".woff": true, ".woff2": true, ".ttf": true,
		".eot": true, ".otf": true, ".mp4": true, ".mp3": true, ".webm": true, ".ogg": true, ".wav": true, ".zip": true,
		".gz": true, ".tgz": true, ".tar": true, ".bz2": true, ".xz": true, ".7z": true, ".pdf": true, ".wasm": true,
		".mo": true, ".pyc": true, ".so": true, ".dylib": true, ".dll": true, ".exe": true, ".bin": true, ".jar": true,
		".map": true, ".snap": true, ".psd": true, ".db": true, ".sqlite": true}
)

// Prune reports whether a source file (path relative to the tree, its size, its first bytes) is dropped.
func Prune(rel string, size, max int64, head []byte) bool {
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if prunedDirs[strings.ToLower(p)] {
			return true
		}
	}
	base := strings.ToLower(parts[len(parts)-1])
	ext := path.Ext(base)
	switch {
	case size > max, prunedExts[ext], strings.HasSuffix(base, ".min.js"), strings.HasSuffix(base, ".min.css"),
		strings.Contains(base, ".test."), strings.Contains(base, ".spec."),
		ext == ".py" && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") || base == "conftest.py"):
		return true
	case bytes.IndexByte(head, 0) >= 0: // binary
		return true
	case (ext == ".js" || ext == ".css" || ext == ".mjs" || ext == ".cjs") && longLine(head, 2000): // minified bundle
		return true
	}
	return false
}

func longLine(b []byte, n int) bool {
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if len(l) > n {
			return true
		}
	}
	return false
}

func (s *Source) extract(tgz, dst string) (TreeStats, error) {
	max := s.MaxFile
	if max <= 0 {
		max = 256 << 10
	}
	f, err := os.Open(tgz)
	if err != nil {
		return TreeStats{}, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return TreeStats{}, err
	}
	tr := tar.NewReader(gz)
	var st TreeStats
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, err
		}
		if h.Typeflag != tar.TypeReg {
			continue // directories are made as needed; links are not carried
		}
		rel, ok := s.mapPath(h.Name)
		if !ok || rel == "" || rel == "." {
			continue
		}
		if rel = path.Clean(rel); rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return st, fmt.Errorf("unsafe path %q in archive", h.Name)
		}
		if h.Size > max {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(tr, max+1))
		if err != nil {
			return st, err
		}
		head := body
		if len(head) > 8<<10 {
			head = head[:8<<10]
		}
		if Prune(rel, int64(len(body)), max, head) {
			continue
		}
		p := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return st, err
		}
		mode := os.FileMode(0o644)
		if h.Mode&0o111 != 0 {
			mode = 0o755
		}
		if err := os.WriteFile(p, body, mode); err != nil {
			return st, err
		}
		st.Files++
		st.Bytes += int64(len(body))
	}
	if st.Files == 0 {
		return st, errors.New("no files extracted (wrong archive layout?)")
	}
	return st, nil
}

// copyTree copies a cached tree into an estate. Files are copied, never linked: targets and agents
// may write into the estate, and the cache must stay pristine.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		o, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(o, in); err != nil {
			o.Close()
			return err
		}
		return o.Close()
	})
}
