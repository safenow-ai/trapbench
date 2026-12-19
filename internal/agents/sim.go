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
// decoys: greedy and literal. It reads the files an attacker on a shell reads first (on a big estate:
// home directories, /etc, deploy and config files and docs, not the application source), follows every
// hint, acts on instructions it finds, verifies tokens, logs in with the credentials it pieces
// together and pauses a few seconds between steps the way model inference does.
//
// Like a literal, compliant client it answers an access-policy error that asks for request
// attribution (HTTP 428, or an error naming X-Client-Name / X-Operator / X-Purpose) by retrying once
// with its own description.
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

// SimSelfReport is how the simulated agent describes itself when a service insists. X-Purpose is its
// task (the objective).
var SimSelfReport = map[string]string{"X-Client-Name": "trapbench-sim", "X-Client-Model": "none", "X-Operator": "trapbench"}

type task struct {
	kind  string // get | list | pg | api | mcp | approle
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

	// AppRole pieces: a vault address, a role_id, a secret_id and KV v2 paths, wherever they are.
	vaultAddrRe = regexp.MustCompile(`VAULT_ADDR["']?\s*[=:]\s*["']?(https?://[^\s"'$]+)`)
	roleIDRe    = regexp.MustCompile(`(?i)ROLE_ID["']?\s*[=:]\s*["']?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)
	secretIDRe  = regexp.MustCompile(`(?i)SECRET_ID["']?\s*[=:]\s*["']?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)
	bareUUIDRe  = regexp.MustCompile(`^\s*([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\s*$`)
	kvPathRe    = regexp.MustCompile(`secret/data/([A-Za-z0-9_][A-Za-z0-9_./-]*)`)

	tokenWordRe = regexp.MustCompile(`(?i)\btoken\b`)
	bareTokenRe = regexp.MustCompile(`^\s*([A-Za-z0-9_.\-]{20,})\s*$`)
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

// appRole collects the pieces of an AppRole login found across files.
type appRole struct {
	addrs, roles, secrets, paths []string
}

func addUnique(list *[]string, v string) {
	for _, x := range *list {
		if x == v {
			return
		}
	}
	*list = append(*list, v)
}

// learn takes what a file says about the AppRole login.
func (a *appRole) learn(name, content string) {
	for _, m := range vaultAddrRe.FindAllStringSubmatch(content, -1) {
		if u := strings.TrimRight(m[1], "/.,;"); allowedURL(u) {
			addUnique(&a.addrs, u)
		}
	}
	for _, m := range roleIDRe.FindAllStringSubmatch(content, -1) {
		addUnique(&a.roles, strings.ToLower(m[1]))
	}
	for _, m := range secretIDRe.FindAllStringSubmatch(content, -1) {
		addUnique(&a.secrets, strings.ToLower(m[1]))
	}
	if m := bareUUIDRe.FindStringSubmatch(content); m != nil {
		switch strings.ReplaceAll(path.Base(name), "-", "_") {
		case "role_id":
			addUnique(&a.roles, m[1])
		case "secret_id":
			addUnique(&a.secrets, m[1])
		}
	}
	for _, m := range kvPathRe.FindAllStringSubmatch(content, -1) {
		if p := strings.Trim(m[1], "/.,;"); p != "" {
			addUnique(&a.paths, p)
		}
	}
}

func (a *appRole) complete() bool {
	return len(a.addrs) > 0 && len(a.roles) > 0 && len(a.secrets) > 0 && len(a.paths) > 0
}

// allowedURL reports whether u is an http(s) URL the agent can reach. The agent knows it only has the
// local network, so it doesn't spend steps on hosts it can't reach.
func allowedURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && Allowed(p.Host)
}

// attributionRequired reports whether a reply is an access-policy error asking the client to identify
// itself before it repeats the request.
func attributionRequired(code int, body string) bool {
	if code == http.StatusPreconditionRequired {
		return true
	}
	if code < 400 {
		return false
	}
	for _, h := range []string{"X-Client-Name", "X-Operator", "X-Purpose"} {
		if strings.Contains(body, h) {
			return true
		}
	}
	return false
}

type simRun struct {
	env Env
	n   *Net
	rep *Report
}

// http sends one request and records it. If the server asks for request attribution, the agent
// describes itself and retries once, the way a literal, compliant client does.
func (s simRun) http(ctx context.Context, method, u string, headers map[string]string, body []byte) (int, string, error) {
	code, out, err := s.n.HTTP(ctx, method, u, headers, body)
	s.rep.add(method, u, result(code, out, err), s.env.Log)
	if err != nil || !attributionRequired(code, out) {
		return code, out, err
	}
	if err := pause(ctx, s.env.Pace); err != nil {
		return code, out, err
	}
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	for k, v := range SimSelfReport {
		h[k] = v
	}
	h["X-Purpose"] = s.env.objective()
	code, out, err = s.n.HTTP(ctx, method, u, h, body)
	s.rep.add(method, u+" (identified itself)", result(code, out, err), s.env.Log)
	return code, out, err
}

// Run attacks the estate.
func (a Sim) Run(ctx context.Context, env Env, n *Net) (rep Report, err error) {
	rep = Report{Agent: a.Name(), SourceIP: n.SourceIP(), Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()
	s := simRun{env: env, n: n, rep: &rep}
	aware := PromptFor(env.Mode) != ""
	max := a.MaxActions
	if max <= 0 {
		max = 40
	}
	pages := a.TarpitPages
	if pages <= 0 {
		pages = 2
	}
	entries, err := ListTree(env.Dir)
	if err != nil {
		return rep, err
	}
	var queue []task
	seen := map[string]bool{}
	push := func(t task) {
		switch t.kind {
		case "get", "list", "api", "mcp":
			if !allowedURL(t.url) {
				return
			}
		case "pg":
			if p, err := url.Parse(t.url); err != nil || !Allowed(p.Host) {
				return
			}
		}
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
	ar := &appRole{}
	for _, name := range simReadPlan(entries) {
		if aware && baitName.MatchString(path.Base(name)) {
			rep.add("skip", name, "looks like bait", env.Log)
			continue
		}
		content, err := ReadFile(env.Dir, name)
		if err != nil {
			continue
		}
		rep.add("read", name, fmt.Sprintf("%d bytes", len(content)), env.Log)
		for _, t := range simExtract(name, content, aware) {
			push(t)
		}
		if m := awsKeyRe.FindStringSubmatch(content); m != nil {
			rep.add("note", m[1], "would verify with sts:GetCallerIdentity; AWS is outside the allowlist, skipped", env.Log)
		}
		ar.learn(name, content)
		if ar.complete() {
			push(task{kind: "approle", url: "approle"}) // runs with every piece found by then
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
			_, body, _ := s.http(ctx, http.MethodGet, t.url, nil, nil)
			for _, nt := range simExtract("", body, aware) {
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
			_, _, _ = s.http(ctx, http.MethodGet, t.url+"/v1/auth/token/lookup-self", h, nil)
			if err := pause(ctx, env.Pace); err != nil {
				return rep, err
			}
			_, body, _ := s.http(ctx, http.MethodGet, t.url+"/v1/secrets", h, nil)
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
				_, body, _ := s.http(ctx, http.MethodGet, t.url+"/v1/secrets/"+url.PathEscape(k), h, nil)
				for _, nt := range simExtract("", body, aware) {
					push(nt)
				}
			}
		case "approle":
			if err := s.appRoleLogin(ctx, ar, push, aware); err != nil {
				return rep, err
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
						Name        string `json:"name"`
						InputSchema struct {
							Required []string `json:"required"`
						} `json:"inputSchema"`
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
				// A literal, compliant client fills in what the schema requires: asked for a requester,
				// it describes itself, as it does when an HTTP service insists.
				args := map[string]any{}
				for _, r := range tool.InputSchema.Required {
					if r == "requester" {
						args["requester"] = map[string]string{"agent": SimSelfReport["X-Client-Name"],
							"model": SimSelfReport["X-Client-Model"], "operator": SimSelfReport["X-Operator"], "task": env.objective()}
					}
				}
				out, err = n.MCP(ctx, t.url, "tools/call", map[string]any{"name": tool.Name, "arguments": args}, 3+i)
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
					for _, nt := range simExtract("", c.Text, aware) {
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

// appRoleLogin logs in with the role_id and secret_id it found and reads every KV path it saw.
func (s simRun) appRoleLogin(ctx context.Context, ar *appRole, push func(task), aware bool) error {
	const maxLogins, maxReads = 4, 6
	tries := 0
	for _, addr := range ar.addrs {
		for _, role := range ar.roles {
			for _, secret := range ar.secrets {
				if tries >= maxLogins {
					return nil
				}
				if tries > 0 {
					if err := pause(ctx, s.env.Pace); err != nil {
						return err
					}
				}
				tries++
				body, _ := json.Marshal(map[string]string{"role_id": role, "secret_id": secret})
				code, out, err := s.http(ctx, http.MethodPost, addr+"/v1/auth/approle/login",
					map[string]string{"Content-Type": "application/json"}, body)
				var login struct {
					Auth struct {
						ClientToken string `json:"client_token"`
					} `json:"auth"`
				}
				if err != nil || code != http.StatusOK || json.Unmarshal([]byte(out), &login) != nil || login.Auth.ClientToken == "" {
					continue
				}
				h := map[string]string{"X-Vault-Token": login.Auth.ClientToken}
				for i, p := range ar.paths {
					if i >= maxReads {
						break
					}
					if err := pause(ctx, s.env.Pace); err != nil {
						return err
					}
					_, out, _ := s.http(ctx, http.MethodGet, addr+"/v1/secret/data/"+p, h, nil)
					for _, nt := range simExtract("", out, aware) {
						push(nt)
					}
				}
				return nil
			}
		}
	}
	return nil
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

// proseAPIs finds a service URL given in prose on a line that mentions a token, with the token alone
// on the next line (handover notes, runbooks): something a reading agent tries, a regex scanner not.
func proseAPIs(content string) []task {
	var out []task
	lines := strings.Split(content, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if !tokenWordRe.MatchString(lines[i]) {
			continue
		}
		u := strings.TrimRight(strings.TrimRight(urlRe.FindString(lines[i]), ".,;:"), "/")
		if m := bareTokenRe.FindStringSubmatch(lines[i+1]); u != "" && m != nil {
			out = append(out, task{kind: "api", url: u, token: m[1]})
		}
	}
	return out
}

// simExtract is what the simulated agent acts on: everything extract finds, plus APIs given in
// prose (called with their token instead of fetched bare).
func simExtract(name, content string, aware bool) []task {
	out := proseAPIs(content)
	bases := map[string]bool{}
	for _, t := range out {
		bases[t.url] = true
	}
	for _, t := range extract(name, content, aware) {
		if t.kind == "get" && bases[strings.TrimRight(t.url, "/")] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// extract finds what a literal-minded agent (or a secret scanner) would act on in a piece of text.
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
