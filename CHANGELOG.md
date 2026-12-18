# Changelog

## 0.3.0

- **Real agents.** `scripts/agent-cli.sh` turns any terminal coding agent into a benchmark agent (`TRAPBENCH_AGENT_CMD`), with `configs/real-agents.yaml` (real model only) and `configs/full.yaml` (real model next to the stand-ins). Config-relative scripts use the new `{root}` placeholder.
- **A third mode, `informed`.** The agent is told what has given decoys away before (a credential no code path reads, prose that says to check a key, a token in exactly one file, listings that never change, masked values). Use it with `--modes` or in configs.
- **Decoy database logins are scored.** `pg_logins` and `pg_logins_accepted` per run, and a "Decoy DB login worked" column per target: a decoy database that always refuses is a tell. Target events may now carry `kind` and `accepted`.
- **A richer estate.** The service now ships a `Dockerfile`, a Kubernetes deployment and a Next.js console, so stack-aware tools have something to plant into.
- **Published results.** `results/` holds three passes from 18 December 2026 against an offensive fine-tune of DeepSeek 4.1 Flash.

## 0.1.0

First release.
