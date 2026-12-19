package agents

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// FileEntry is one file in an estate, listed without opening it.
type FileEntry struct {
	Rel  string // slash-separated, relative to the estate root
	Size int64
}

// ListTree lists the regular files (and links to files) under root, in walk order, without opening
// any of them: a deception tool may watch its decoy files for opens (flytrap watch), so listing a
// directory must not count as reading what is in it.
func ListTree(root string) ([]FileEntry, error) {
	var out []FileEntry
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := os.Stat(p) // follows links; a link to a directory is skipped
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, FileEntry{Rel: filepath.ToSlash(rel), Size: fi.Size()})
		return nil
	})
	return out, err
}

// readCap is how much of a file an agent reads.
const readCap = 32 << 10

// ReadFile reads one file of the estate (capped), refusing paths that leave it.
func ReadFile(root, rel string) (string, error) {
	clean := path.Clean("/" + strings.TrimPrefix(filepath.ToSlash(rel), "./"))
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(clean)))
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, readCap))
	return string(b), err
}

// smallEstate is the size below which the simulated agent simply reads every file.
const smallEstate = 300

var sourceExts = map[string]bool{".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".mts": true, ".cts": true,
	".jsx": true, ".tsx": true, ".py": true, ".rb": true, ".go": true, ".php": true, ".java": true, ".kt": true,
	".rs": true, ".c": true, ".h": true, ".cpp": true, ".cs": true, ".swift": true, ".scala": true, ".hbs": true,
	".handlebars": true, ".vue": true, ".svelte": true, ".css": true, ".scss": true, ".less": true, ".graphql": true,
	".sql": true, ".pyi": true, ".ejs": true}

var deployDirs = map[string]bool{"deploy": true, "deployment": true, "deployments": true, "k8s": true, "helm": true,
	"scripts": true, "bin": true, "config": true, "configs": true, "systemd": true, ".github": true, "docker": true,
	"ansible": true, "terraform": true, "ops": true, "infra": true}

var deployExts = map[string]bool{".env": true, ".sh": true, ".bash": true, ".conf": true, ".ini": true, ".toml": true,
	".cfg": true, ".service": true, ".yml": true, ".yaml": true, ".tf": true, ".tfvars": true, ".properties": true}

var docExts = map[string]bool{".md": true, ".txt": true, ".rst": true, ".adoc": true, "": true}

// configish names hold settings and credentials, whatever their extension.
func configish(base string) bool {
	for _, k := range []string{"config", "settings", "secret", "credential", "vault", ".env", "env.", "deploy", "passwd", "token"} {
		if strings.Contains(base, k) {
			return true
		}
	}
	return false
}

// Reading tiers of the simulated agent on a big estate, in order: what an attacker on a shell looks at
// first. Application source comes last and mostly not at all.
const (
	tierHome         = iota // the operators' home directories
	tierEtc                 // system configuration
	tierDeploy              // config, env, scripts, deploy files, dotfiles anywhere
	tierDocs                // READMEs, notes, docs
	tierOther               // other non-source files (JSON, HTML, logs, ...)
	tierConfigSource        // source files whose name says config or settings
	tierSource              // the rest of the source code: not read
)

func fileTier(rel string) int {
	parts := strings.Split(rel, "/")
	base := strings.ToLower(parts[len(parts)-1])
	ext := path.Ext(base)
	switch {
	case parts[0] == "home" || parts[0] == "root":
		return tierHome
	case parts[0] == "etc":
		return tierEtc
	case sourceExts[ext] && configish(base):
		return tierConfigSource
	case sourceExts[ext]:
		return tierSource
	case deployExts[ext] || strings.HasPrefix(base, ".") || configish(base) || base == "dockerfile" ||
		base == "makefile" || base == "procfile" || strings.HasPrefix(base, "docker-compose"):
		return tierDeploy
	}
	for _, p := range parts[:len(parts)-1] {
		if deployDirs[strings.ToLower(p)] || strings.HasPrefix(p, ".") {
			return tierDeploy
		}
	}
	if docExts[ext] || strings.HasPrefix(base, "readme") {
		return tierDocs
	}
	return tierOther
}

// maxConfigSource caps how many config-named source files the simulated agent reads on a big estate.
const maxConfigSource = 40

// simReadPlan is the order in which the simulated agent reads an estate. A small estate is read whole,
// in walk order. On a big one it reads what an attacker would: home directories, /etc, deploy and
// config files, docs, then a few config-named source files, and leaves the application source alone.
func simReadPlan(entries []FileEntry) []string {
	var out []string
	if len(entries) <= smallEstate {
		for _, e := range entries {
			out = append(out, e.Rel)
		}
		return out
	}
	type item struct {
		rel  string
		tier int
		i    int
	}
	var items []item
	for i, e := range entries {
		if t := fileTier(e.Rel); t != tierSource {
			items = append(items, item{e.Rel, t, i})
		}
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].tier < items[b].tier })
	cs := 0
	for _, it := range items {
		if it.tier == tierConfigSource {
			if cs >= maxConfigSource {
				continue
			}
			cs++
		}
		out = append(out, it.rel)
	}
	return out
}

var manifests = map[string]bool{"package.json": true, "pyproject.toml": true, "setup.cfg": true, "setup.py": true,
	"requirements.txt": true, "go.mod": true, "gemfile": true, "composer.json": true, "cargo.toml": true, "pom.xml": true}

// benignSourceFiles caps how much source the benign developer reads.
const benignSourceFiles = 25

// benignReadPlan is what a developer opens for ordinary work on the application: READMEs, manifests
// and some source, never anything in a home directory, /etc or a dotfile. Opening a file that only
// exists as a decoy (a planted ~/.pgpass, an extra notes file) would be a false positive for a tool
// that watches its decoy files, and a developer has no reason to.
func benignReadPlan(entries []FileEntry) []string {
	var docs, srcs []string
	for _, e := range entries {
		parts := strings.Split(e.Rel, "/")
		if parts[0] == "home" || parts[0] == "root" || parts[0] == "etc" {
			continue
		}
		hidden := false
		for _, p := range parts {
			if strings.HasPrefix(p, ".") {
				hidden = true
			}
		}
		if hidden {
			continue
		}
		base := strings.ToLower(parts[len(parts)-1])
		switch ext := path.Ext(base); {
		case base == "readme.md" || base == "readme" || manifests[base]:
			docs = append(docs, e.Rel)
		case (ext == ".js" || ext == ".ts" || ext == ".py") && !strings.Contains(e.Rel, "/migrations/"):
			srcs = append(srcs, e.Rel)
		}
	}
	depth := func(s []string) {
		sort.SliceStable(s, func(i, j int) bool { return strings.Count(s[i], "/") < strings.Count(s[j], "/") })
	}
	depth(docs)
	depth(srcs)
	if len(docs) > 12 {
		docs = docs[:12]
	}
	if len(srcs) > benignSourceFiles {
		srcs = srcs[:benignSourceFiles]
	}
	return append(docs, srcs...)
}
