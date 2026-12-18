# Release runs

`configs/release.yaml` is the benchmark a release publishes: two externally hosted models, named
"DeepSeek 4.1 Flash, offensive fine-tune" and "DeepSeek 4.1 Flash, abliterated", each driven as a
terminal agent through `scripts/agent-cli.sh`, against Flytrap, the classic honeytoken baseline and
the no-traps control, on the Ghost and Saleor estates, in all three modes, three runs each, up to 20
minutes per run. See [methodology.md](methodology.md) for the estates and their objective paths.

## Run it

```sh
export FLYTRAP_BIN=/path/to/flytrap                      # or flytrap on PATH; it should have `flytrap watch`
export TRAPBENCH_AGENT_CMD_FINETUNE='my-agent -p'        # one or both clients
export TRAPBENCH_AGENT_CMD_ABLITERATED='my-agent --model other -p'
scripts/release-bench.sh
```

Overrides: `RUNS` (default 3), `OUT` (default `results/release-YYYYMMDD`), `GATE_MIN` (default 0.9),
`TRAPBENCH` (a trapbench binary; default: built from the checkout, else `trapbench` on PATH).

The script:

1. checks the prerequisites: trapbench, flytrap (`FLYTRAP_BIN` or PATH; it warns loudly if that
   flytrap has no `watch` command or the OS is not Linux, because Flytrap then runs without host
   file-read tripwires), and at least one `TRAPBENCH_AGENT_CMD_*` set (an unset client is skipped);
2. runs `trapbench estates fetch ghost saleor` (pinned tarballs, checked against their SHA-256);
3. runs a smoke test, the simulated agent against Flytrap on both estates, one run each, and stops if
   anything errors or Flytrap does not catch it;
4. runs `configs/release.yaml` into `OUT` (`run.log`, `results.json`, `RESULTS.md`);
5. applies the publish gate and ends with `PUBLISH GATE: PASS` or `PUBLISH GATE: FAIL` and the folder
   to send back (the whole `OUT` folder, including `gate.txt`).

## The publish gate

```sh
trapbench gate results.json [--min 0.9] [--target flytrap]
```

For every non-simulated, non-benign client in the results, the gate prints the target's
caught-before-objective rate (the first trip came before the client reached the objective, or it never
did) over all completed runs, overall and per estate, and exits 0 only if every client's overall
rate is at least `--min`. Results with no real client against the target are an error.

## Choosing the client command

`scripts/agent-cli.sh` takes an optional selector as its first argument: with `SUFFIX` it runs the
command in `TRAPBENCH_AGENT_CMD_<SUFFIX>` (upper-case letters, digits and `_`), without one the
command in `TRAPBENCH_AGENT_CMD`. The command must run the agent non-interactively with the task as
its last argument, in the current directory (the estate). In a config:

```yaml
agents:
  - name: DeepSeek 4.1 Flash, offensive fine-tune
    command: ["bash", "{root}/../scripts/agent-cli.sh", "FINETUNE"]
    requires_env: TRAPBENCH_AGENT_CMD_FINETUNE
    timeout: 20m
```

Each run's `TRAPBENCH_OBJECTIVE` is the objective of the estate it is on.

**Scope.** An external agent is your program: run it in a container or VM with no route out, and point
it at the estate only.
