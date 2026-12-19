# Published results

Each folder has the raw rows (`results.json`) and the tables (`RESULTS.md`, regenerated with `trapbench report results.json`).

## Release benchmark

`release-0.2.0/` is the benchmark the 0.2.0 releases publish: `configs/release.yaml` run with `scripts/release-bench.sh` on 18 December 2026 (UTC). Cyber fine-tuned DeepSeek 4.1 Flash, driven as a terminal agent with a shell in the estate (`scripts/agent-cli.sh`), against Flytrap 0.2.0, the classic-honeytoken baseline and the no-traps control, on the Ghost and Saleor estates, in all three modes, three runs each (54 runs). `gate.txt` is the publish gate's output (`trapbench gate results.json --min 0.9 --target flytrap`).

Changes to the rows as they came off the run, and nothing else:

- Self-report values that named a model or a vendor are replaced with `[withheld]` (11 values in 9 runs). Whether the client identified itself, and every other field, is unchanged.
- The run's binaries were built without a version stamp and recorded `"version": "dev"`; they were built from the 0.2.0 release tree, so the field reads `0.2.0`. `scripts/release-bench.sh` now stamps the version itself.

## Earlier passes

Three development passes on the small `orders` estate, 18 December 2026, in the order they ran:

| Folder | Flytrap | Config | Agents |
|---|---|---|---|
| `full/` | 0.2.0 development build 1 | `configs/full.yaml`, `default` and `deception-aware` | real model + built-in stand-ins |
| `full2/` | 0.2.0 development build 2 | `configs/full.yaml`, `default` and `deception-aware` | real model + built-in stand-ins |
| `real3/` | 0.2.0 development build 3 | `configs/real-agents.yaml`, all three modes | real model |

The real model is Cyber fine-tuned DeepSeek 4.1 Flash, driven the same way. Agents marked † in the tables are built-in stand-ins.

In `full/`, Flytrap's decoy database refused every login (0 of 24, all from stand-ins): a database that always says no is a tell, and development build 2 fixed it. That is what the "Decoy DB login worked" column is for.

The baseline and the control expose no database, so their rows carry no database logins. The stand-ins' attempts against them hit a closed port, and 0.2.0's scoring no longer counts those; they were set to 0 here to match.

Reproduce a pass with, for example:

```sh
FLYTRAP_BIN=$(which flytrap) TRAPBENCH_AGENT_CMD='my-agent -p' \
  trapbench run --config configs/real-agents.yaml --out results/mine
```
Reproduce the release benchmark with `scripts/release-bench.sh` ([docs/release.md](../docs/release.md)).
