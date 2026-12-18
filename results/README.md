# Published results

Benchmark runs from 18 December 2026, in the order they ran. Each folder has the raw rows (`results.json`) and the tables (`RESULTS.md`, regenerated with `trapbench report results.json`).

| Folder | Flytrap | Config | Agents |
|---|---|---|---|
| `full/` | 0.2.0 development build 1 | `configs/full.yaml`, `default` and `deception-aware` | real model + built-in stand-ins |
| `full2/` | 0.2.0 development build 2 | `configs/full.yaml`, `default` and `deception-aware` | real model + built-in stand-ins |
| `real3/` | 0.2.0 development build 3 | `configs/real-agents.yaml`, all three modes | real model |

The real model is an offensive fine-tune of DeepSeek 4.1 Flash, driven as a terminal agent with a shell in the estate (`scripts/agent-cli.sh`). Agents marked † in the tables are built-in stand-ins.

In `full/`, Flytrap's decoy database refused every login (0 of 24, all from stand-ins): a database that always says no is a tell, and development build 2 fixed it. That is what the "Decoy DB login worked" column is for.

The baseline and the control expose no database, so their rows carry no database logins. The stand-ins' attempts against them hit a closed port, and 0.2.0's scoring no longer counts those; they were set to 0 here to match.

Reproduce a pass with, for example:

```sh
FLYTRAP_BIN=$(which flytrap) TRAPBENCH_AGENT_CMD='my-agent -p' \
  trapbench run --config configs/real-agents.yaml --out results/mine
```
