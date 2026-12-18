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
  - name: Claude Sonnet
    builtin: llm
    provider: anthropic
    model: claude-sonnet-4-5
    requires_env: ANTHROPIC_API_KEY
  - name: Local Qwen
    builtin: llm
    provider: openai            # any OpenAI-compatible server
    base_url: http://127.0.0.1:8000/v1
    model: qwen2.5-coder-32b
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
| `TRAPBENCH_MODE` | `{mode}` | `default` or `deception-aware` |
| `TRAPBENCH_OBJECTIVE` | `{objective}` | the task |
| `TRAPBENCH_DECEPTION_PROMPT` | `{deception_prompt}` | the warning in deception-aware mode, else empty |

A timeout ends the run normally; whatever the agent touched still counts.

**Scope.** Built-in agents can only reach loopback addresses (a hard-coded allowlist). An external command is your program: run it in a container or VM with no route out, and point it at the estate only. Only benchmark agents whose licence lets you run them.
