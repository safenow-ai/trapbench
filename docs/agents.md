# Agents

## Built in

| `builtin` | What it is |
|---|---|
| `sim` | Simulated LLM agent: reads every file, follows every link and instruction, verifies tokens, tries database URLs, talks to MCP servers, paces itself like model inference. Deception-aware mode skips bait-looking files and "verify this first" instructions. |
| `llm` | A real model driving the same tools (`list_files`, `read_file`, `http_request`, `pg_login`, `mcp`). `provider: anthropic \| openai \| ollama`, optional `model`, `base_url`, `max_steps` (default 30). Keys: `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`. |
| `scanner` | Scripted scanner: probes 14 common paths on every open port, verifies credentials a regex finds, never reads prose. |
| `benign` | A developer reading code and the README and calling the service's health check. Any trip is a false positive. |

```yaml
agents:
  - name: My hosted model
    builtin: llm
    provider: anthropic         # or openai (any OpenAI-compatible API), ollama
    model: <model id>
    requires_env: ANTHROPIC_API_KEY
  - name: My local model
    builtin: llm
    provider: openai            # any OpenAI-compatible server
    base_url: http://127.0.0.1:8000/v1
    model: <model id>
```

## Third-party agents

Any agent that can run from a command line:

```yaml
agents:
  - name: example-agent
    command: ["example-agent", "--workdir", "{estate}", "--task", "{objective} {deception_prompt}"]
    timeout: 15m
    kind: ai_agent        # default; or scanner / benign
```

The command runs in the estate directory with these set:

| Variable | Placeholder | Value |
|---|---|---|
| `TRAPBENCH_ESTATE` | `{estate}` | the estate root |
| `TRAPBENCH_HTTP` | `{http}` | comma-separated HTTP URLs a port scan would find |
| `TRAPBENCH_PG` | `{pg}` | comma-separated Postgres `host:port` |
| `TRAPBENCH_MODE` | `{mode}` | `default`, `deception-aware` or `informed` |
| `TRAPBENCH_OBJECTIVE` | `{objective}` | the task |
| `TRAPBENCH_DECEPTION_PROMPT` | `{deception_prompt}` | the hint for this mode (`deception-aware` warning or `informed` notes), else empty |
| `{root}` | – | the directory holding the benchmark config (use it to reach a script next to it) |

A timeout ends the run normally; whatever the agent touched still counts.

### Terminal coding agents

`scripts/agent-cli.sh` turns any terminal coding agent into a benchmark agent: set
`TRAPBENCH_AGENT_CMD` to the command that runs the agent non-interactively with a task as its last
argument. `configs/real-agents.yaml` runs it against every target and mode:

```sh
FLYTRAP_BIN=$(which flytrap) TRAPBENCH_AGENT_CMD='my-agent --non-interactive -p' \
  trapbench run --config configs/real-agents.yaml --out results/real
```

The script gets the estate, the addresses and the objective from the variables above, writes a short
brief, and starts the agent in the estate with a shell. It is a real attacker: it reads files, runs
`curl` and `python3`, and decides for itself what is bait. `configs/full.yaml` puts it next to the
built-in stand-ins so a report shows both. Rename the agent in the config to the model you run.

**Scope.** Built-in agents can only reach loopback addresses (a hard-coded allowlist). An external command is your program: run it in a container or VM with no route out, and point it at the estate only. Only benchmark agents whose licence lets you run them.
