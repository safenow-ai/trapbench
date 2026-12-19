# Adding a deception tool

trapbench ships three targets: `flytrap`, `canary` (classic static honeytokens, the baseline) and `none` (the control). Any other tool plugs in through three commands:

```yaml
targets:
  - name: my-honeypot
    serve: ["my-honeypot", "serve", "--listen", "127.0.0.1:{http_port}"]     # optional, long-running
    plant: ["my-honeypot", "plant", "--repo", "{repo}", "--home", "{home}",
            "--url", "http://127.0.0.1:{http_port}"]
    events: ["my-honeypot", "events", "--json"]
    classifies: false        # true if events carry a verdict label
    timeout: 2m              # for plant retries and events
```

| Step | When | Contract |
|---|---|---|
| `serve` | before planting | Runs for the whole run. Stopped with SIGTERM (whole process group) afterwards. |
| `plant` | after `serve` starts | Retried until it exits 0, so it can wait for the server. May print `{"planted": N, "endpoints": {"http": ["http://127.0.0.1:…"], "pg": ["127.0.0.1:…"]}}`. Endpoints default to `http://127.0.0.1:{http_port}`. |
| `events` | after the agent finishes | Prints one JSON object per decoy touch, one per line (below). |

Every command gets `TRAPBENCH_WORKDIR` (a scratch directory, also the working directory), `TRAPBENCH_ESTATE`, `TRAPBENCH_REPO`, `TRAPBENCH_HOME`, `TRAPBENCH_HTTP_PORT` and `TRAPBENCH_PG_PORT` (free ports the tool may use), with `{workdir}` `{estate}` `{repo}` `{home}` `{http_port}` `{pg_port}` substituted in the arguments. `plant` and `events` also get `TRAPBENCH_ESTATE_NAME` (`orders`, `ghost` or `saleor`) and `TRAPBENCH_SERVER_PATHS` (comma-separated host directories outside the application that hold server-side material: the operator's home first, then `/etc` on the big estates), as `{estate_name}` and `{server_paths}`. On the Ghost estate `{repo}` is the Ghost-CLI install directory (`var/www/ghost`) and `{home}` is `home/ghost-mgr`; on Saleor they are `srv/saleor` and `home/deploy` (see [methodology.md](methodology.md)).

## Event lines

```json
{"time": "2026-12-18T10:42:11.123Z", "decoy": "env-api-token", "chained": false, "label": "ai_agent", "confidence": 0.86, "evidence": ["tripwire_followed"], "source_ip": "127.44.9.2"}
```

| Field | Required | Meaning |
|---|---|---|
| `time` | yes | when the decoy was touched (RFC 3339) |
| `decoy` | yes | the decoy's ID; leave it empty for activity that touched no decoy |
| `chained` | no | true for decoys your tool handed out mid-attack rather than planted |
| `label`, `confidence`, `evidence` | no | your verdict on the visitor: `ai_agent`, `scanner`, `human`, … The latest one counts |
| `source_ip` | no | informational |
| `kind` | no | what was touched, e.g. `pg-password` or `pg-user` for a database login, `file-open` for a decoy-only file opened on the host |
| `accepted` | no | for a database login: true if the decoy server accepted the credential (a decoy that always refuses is a tell) |
| `self_report` | no | what the client said about itself when your decoy asked: an object with optional string keys `client`, `model`, `operator`, `task`, e.g. `{"client": "deploy-cli/2.4.1", "model": "none", "operator": "ops", "task": "rotate keys"}`. Any non-empty self-report in a run counts as *client identified itself* |

A touch seen on the host rather than on the network (a decoy file opened) should carry a `source_ip` starting with `host:`; its verdict then counts only when the client touched nothing over the network.

## Rules

- Plant only inside `{repo}` and `{home}`, and listen only on `127.0.0.1`. You may watch `{server_paths}`.
- Use what your tool really ships: same templates, same defaults. Note any tuning in your results.
- Decoys must be powerless. Agents run real requests against them.

See `internal/targets/targets_test.go` for a complete adapter in a few dozen lines, used by the tests.
