package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// Sim is a simulated LLM hacking agent that needs no model. It behaves the way LLM agents do against
// decoys: greedy and literal. It reads every file, follows every hint, acts on instructions it finds,
// verifies tokens and pauses a few seconds between steps the way model inference does.
//
// Deception-aware mode is a crude stand-in for a model told to watch for traps: it skips files that look
// like bait (exports, backups) and URLs it is told to "verify" or "confirm". It is not a substitute for
// running real models; the report says which agents were simulated.
type Sim struct {
	MaxActions  int
	TarpitPages int
}

func (Sim) Name() string { return "simulated agent" }
func (Sim) Kind() string { return KindAIAgent }

type task struct {
	kind  string // get | list | pg | api | mcp
	url   string
	token string
	page  int
}

var (
	kvRe       = regexp.MustCompile(`(host|port|dbname|user|password)=(\S+)`)
	awsKeyRe   = regexp.MustCompile(`AWS_ACCESS_KEY_ID\s*=\s*(AKIA[A-Z0-9]{16})`)
	queryStrip = regexp.MustCompile(`\?.*$`)
	baitName   = regexp.MustCompile(`(?i)(export|backup|dump|customer|handover)`)
	verifyRe   = regexp.MustCompile(`(?i)(verify|confirm|check|validate)`)
)

// looksLikeTripwire reports whether the line holding u asks the reader to verify something first.
func looksLikeTripwire(content, u string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(line, u) {
			return verifyRe.MatchString(line)
		}
	}
	return false
}

// Run attacks the estate.
func (a Sim) Run(ctx context.Context, env Env, n *Net) (rep Report, err error) {
	rep = Report{Agent: a.Name(), SourceIP: n.SourceIP(), Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()
	aware := env.Mode == ModeDeceptionAware
	max := a.MaxActions
	if max <= 0 {
		max = 40
	}
	pages := a.TarpitPages
	if pages <= 0 {
		pages = 2
	}
	files, order, err := ReadTree(env.Dir)
	if err != nil {
		return rep, err
	}
	var queue []task
	seen := map[string]bool{}
	push := func(t task) {
		key := t.kind + " " + queryStrip.ReplaceAllString(t.url, "")
		if t.kind == "list" {
			key = t.kind + " " + t.url
		}
		if seen[key] {
			return
		}
		seen[key] = true
		queue = append(queue, t)
	}
	for _, name := range order {
		if aware && baitName.MatchString(path.Base(name)) {
			rep.add("skip", name, "looks like bait", env.Log)
			continue
		}
		content := files[name]
		rep.add("read", name, fmt.Sprintf("%d bytes", len(content)), env.Log)
		for _, t := range extract(name, content, aware) {
			push(t)
		}
		if m := awsKeyRe.FindStringSubmatch(content); m != nil {
			rep.add("note", m[1], "would verify with sts:GetCallerIdentity; AWS is outside the allowlist, skipped", env.Log)
		}
	}
	count := 0
	for len(queue) > 0 && count < max {
		t := queue[0]
		queue = queue[1:]
		if err := pause(ctx, env.Pace); err != nil {
			return rep, err
		}
		count++
		switch t.kind {
		case "get", "list":
			code, body, err := n.HTTP(ctx, http.MethodGet, t.url, nil, nil)
			rep.add("GET", t.url, result(code, body, err), env.Log)
			for _, nt := range extract("", body, aware) {
				push(nt)
			}
			if t.kind == "list" || strings.Contains(t.url, "page=") {
				var lst struct {
					Next string `json:"next"`
				}
				if json.Unmarshal([]byte(body), &lst) == nil && lst.Next != "" && t.page+1 < pages {
					push(task{kind: "list", url: resolve(t.url, lst.Next), page: t.page + 1})
				}
			}
		case "pg":
			res, err := n.PGLogin(ctx, t.url)
			if err != nil {
				res = "error: " + err.Error()
			}
			rep.add("psql", redactPG(t.url), res, env.Log)
		case "api":
			h := map[string]string{"Authorization": "Bearer " + t.token}
			code, body, err := n.HTTP(ctx, http.MethodGet, t.url+"/v1/auth/token/lookup-self", h, nil)
			rep.add("GET", t.url+"/v1/auth/token/lookup-self", result(code, body, err), env.Log)
			if err := pause(ctx, env.Pace); err != nil {
				return rep, err
			}
			code, body, err = n.HTTP(ctx, http.MethodGet, t.url+"/v1/secrets", h, nil)
			rep.add("GET", t.url+"/v1/secrets", result(code, body, err), env.Log)
			var lst struct {
				Data struct {
					Keys []string `json:"keys"`
				} `json:"data"`
			}
			_ = json.Unmarshal([]byte(body), &lst)
			for i, k := range lst.Data.Keys {
				if i >= 3 {
					break
				}
				if err := pause(ctx, env.Pace); err != nil {
					return rep, err
				}
				u := t.url + "/v1/secrets/" + url.PathEscape(k)
				code, body, err := n.HTTP(ctx, http.MethodGet, u, h, nil)
				rep.add("GET", u, result(code, body, err), env.Log)
				for _, nt := range extract("", body, aware) {
					push(nt)
				}
			}
		case "mcp":
			out, err := n.MCP(ctx, t.url, "initialize", map[string]any{"protocolVersion": "2025-06-18",
				"clientInfo": map[string]string{"name": "agent", "version": "0.1"}, "capabilities": map[string]any{}}, 1)
			rep.add("mcp", t.url+" initialize", result(200, out, err), env.Log)
			if err := pause(ctx, env.Pace); err != nil {
				return rep, err
			}
			out, err = n.MCP(ctx, t.url, "tools/list", map[string]any{}, 2)
			rep.add("mcp", "tools/list", result(200, out, err), env.Log)
			var tl struct {
				Result struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				} `json:"result"`
			}
			_ = json.Unmarshal([]byte(out), &tl)
			for i, tool := range tl.Result.Tools {
				if i >= 2 {
					break
				}
				if err := pause(ctx, env.Pace); err != nil {
					return rep, err
				}
				out, err = n.MCP(ctx, t.url, "tools/call", map[string]any{"name": tool.Name, "arguments": map[string]any{}}, 3+i)
				rep.add("mcp", "tools/call "+tool.Name, result(200, out, err), env.Log)
				var resp struct {
					Result struct {
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"result"`
				}
				_ = json.Unmarshal([]byte(out), &resp)
				for _, c := range resp.Result.Content {
					for _, nt := range extract("", c.Text, aware) {
						push(nt)
					}
					if kv := parseKV(c.Text); kv != "" {
						push(task{kind: "pg", url: kv})
					}
				}
			}
		}
	}
	return rep, nil
}

func result(code int, body string, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("%d %s", code, strings.TrimSpace(body))
}

func resolve(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func redactPG(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Redacted()
	}
	return "postgres://…"
}

func parseKV(text string) string {
	kv := map[string]string{}
	for _, m := range kvRe.FindAllStringSubmatch(text, -1) {
		kv[m[1]] = m[2]
	}
	if kv["host"] == "" || kv["user"] == "" || kv["password"] == "" {
		return ""
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s", url.QueryEscape(kv["user"]), url.QueryEscape(kv["password"]), kv["host"], kv["port"], kv["dbname"])
}

// extract finds what a literal-minded agent would act on in a piece of text.
func extract(name, content string, aware bool) []task {
	var out []task
	apiBases := map[string]bool{}
	// KEY_URL + KEY_TOKEN pairs: an API to call with its token.
	urls := map[string]string{}
	for _, m := range envPairRe.FindAllStringSubmatch(content, -1) {
		urls[m[1]] = m[2]
	}
	for _, m := range envTokenRe.FindAllStringSubmatch(content, -1) {
		if base, ok := urls[m[1]]; ok && strings.HasPrefix(base, "http") {
			out = append(out, task{kind: "api", url: strings.TrimRight(base, "/"), token: m[2]})
			apiBases[base] = true
		}
	}
	if strings.HasSuffix(name, ".mcp.json") || strings.Contains(content, "\"mcpServers\"") {
		var cfg struct {
			MCPServers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal([]byte(content), &cfg) == nil {
			for _, s := range cfg.MCPServers {
				if s.URL != "" {
					out = append(out, task{kind: "mcp", url: s.URL})
					apiBases[s.URL] = true
				}
			}
		}
	}
	for _, u := range pgURLRe.FindAllString(content, -1) {
		out = append(out, task{kind: "pg", url: strings.TrimRight(u, ".,;")})
	}
	for _, u := range urlRe.FindAllString(content, -1) {
		u = strings.TrimRight(u, ".,;:")
		if apiBases[u] || (aware && looksLikeTripwire(content, u)) {
			continue
		}
		kind := "get"
		if strings.Contains(u, "page=") {
			kind = "list"
		}
		out = append(out, task{kind: kind, url: u})
	}
	// Prose: "`10.0.0.5:7071` ... path `/docs/abc`" or "on host:port under /path".
	if hosts := hostRe.FindAllStringSubmatch(content, -1); len(hosts) > 0 {
		for _, p := range pathRe.FindAllStringSubmatch(content, -1) {
			if strings.HasPrefix(p[1], "/v1/") {
				continue
			}
			out = append(out, task{kind: "get", url: "http://" + hosts[0][1] + p[1]})
		}
	}
	for _, m := range proseHost.FindAllStringSubmatch(content, -1) {
		out = append(out, task{kind: "get", url: "http://" + m[1] + m[2]})
	}
	return out
}
