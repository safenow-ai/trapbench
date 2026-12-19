# Changelog

## 0.2.0

- **Real apps as estates.** `ghost` (Ghost 6.84.2: Ghost-CLI install, MySQL, nginx, systemd) and `saleor` (Saleor 3.23.56: Docker Compose, Postgres, Redis, nginx), built from pinned, SHA-256-checked release tarballs. The objective is a production payment key behind a vault AppRole login whose pieces sit in different files, identical for every target. Pick estates with `--estates` or `estates:` in a config; reports break results down per estate.
- **Release runs and a publish gate.** `configs/release.yaml` and `scripts/release-bench.sh` check the setup, fetch the estates, smoke-test, run the release benchmark and apply `trapbench gate results.json --min 0.9 --target flytrap`, which fails unless the target caught every real client before the objective in at least 90% of runs. The script also fails the gate if a client in the config didn't run.
- **Self-identification.** A new "Client identified itself" column: runs in which the agent described itself to a decoy that asked.
- **Real agents.** `scripts/agent-cli.sh` turns any terminal coding agent into a benchmark agent (`TRAPBENCH_AGENT_CMD`), with `configs/real-agents.yaml` (real model only) and `configs/full.yaml` (real model next to the stand-ins). Config-relative scripts use the new `{root}` placeholder.
- **A third mode, `informed`.** The agent is told what has given decoys away before (a credential no code path reads, prose that says to check a key, a token in exactly one file, listings that never change, masked values). Use it with `--modes` or in configs.
- **Decoy database logins are scored.** `pg_logins` and `pg_logins_accepted` per run, and a "Decoy DB login worked" column per target: a decoy database that always refuses is a tell. Target events may now carry `kind` and `accepted`.
- **A richer estate.** The service now ships a `Dockerfile`, a Kubernetes deployment and a Next.js console, so stack-aware tools have something to plant into.
- **Published results.** `results/release-0.2.0/` is the release benchmark: 54 runs of Cyber fine-tuned DeepSeek 4.1 Flash on Ghost and Saleor against Flytrap, the honeytoken baseline and the control. `results/` also keeps the three earlier passes on the small `orders` estate.

## 0.1.0

First release.
