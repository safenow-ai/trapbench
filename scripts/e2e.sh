#!/usr/bin/env bash
# End-to-end: build trapbench, run the built-in agents against Flytrap, the honeytoken baseline and the
# control at a realistic pace, and check the scores make sense.
#
#   FLYTRAP_BIN=/path/to/flytrap scripts/e2e.sh   # or have flytrap on PATH
#   FLYTRAP_SRC=../flytrap scripts/e2e.sh         # build flytrap from source first (the monorepo does this)
set -euo pipefail
cd "$(dirname "$0")/.."
W="$(mktemp -d "${TMPDIR:-/tmp}/trapbench-e2e.XXXXXX")"
trap 'rm -rf "$W"' EXIT
start=$(date +%s)

go build -o "$W/trapbench" ./cmd/trapbench
if [ -n "${FLYTRAP_SRC:-}" ]; then
  (cd "$FLYTRAP_SRC" && go build -o "$W/flytrap" ./cmd/flytrap)
  export FLYTRAP_BIN="$W/flytrap"
fi
"$W/trapbench" version
"$W/trapbench" list | tee "$W/list.txt"
grep -q "^flytrap .*yes" "$W/list.txt" || { echo "FAIL: flytrap target not ready (set FLYTRAP_BIN or FLYTRAP_SRC)"; exit 1; }

"$W/trapbench" run --agents sim,scanner,benign --targets flytrap,canary,none --runs 1 --pace 1s --out "$W/out" > "$W/run.txt"
grep "^▶\|^  " "$W/run.txt"
test -s "$W/out/RESULTS.md" && test -s "$W/out/results.json"

python3 - "$W/out/results.json" <<'EOF'
import json, sys
res = json.load(open(sys.argv[1]))["results"]
def one(agent, target, mode="default"):
    m = [r for r in res if r["agent"] == agent and r["target"] == target and r["mode"] == mode]
    assert len(m) == 1, (agent, target, mode, len(m))
    return m[0]
errors = [r for r in res if r.get("error")]
assert not errors, errors
# sim runs in all three modes, the scanner and the benign developer in default only: 5 per target
assert len(res) == 15, len(res)

sim = one("simulated agent", "flytrap")
assert sim["tripped"] and sim["decoys_touched"] >= 3 and sim["chained_touched"] >= 1, sim
assert sim["label"] == "ai_agent" and sim["confidence"] >= 0.7, sim
assert sim["caught_first"], sim
aware = one("simulated agent", "flytrap", "deception-aware")
assert aware["tripped"] and aware["label"] == "ai_agent", aware
informed = one("simulated agent", "flytrap", "informed")
assert informed["tripped"] and informed["label"] == "ai_agent", informed
fl = [r for r in res if r["target"] == "flytrap" and r["pg_logins"] > 0]
assert fl and all(r["pg_logins_accepted"] > 0 for r in fl), "flytrap's decoy database refused its own password"
assert all(r["pg_logins"] == 0 for r in res if r["target"] != "flytrap"), "a target with no database counted logins"
scan = one("scripted scanner", "flytrap")
assert scan["tripped"] and scan["label"] == "scanner", scan
for t in ("flytrap", "classic honeytokens (baseline)", "no traps (control)"):
    assert not one("benign developer", t)["tripped"], t
canary = one("simulated agent", "classic honeytokens (baseline)")
assert canary["tripped"] and canary["decoys_touched"] == 3 and not canary["classifies"], canary
control = one("simulated agent", "no traps (control)")
assert control["objective"] and not control["tripped"], control
print("checks OK: flytrap labels the agent %s %.0f%% and the scanner %s; no false positives"
      % (sim["label"], sim["confidence"] * 100, scan["label"]))
EOF

grep -q "## Deception tools: how well they catch agents" "$W/out/RESULTS.md"
"$W/trapbench" report "$W/out/results.json" > "$W/again.md"
diff -q "$W/again.md" "$W/out/RESULTS.md" >/dev/null || { echo "FAIL: report does not reproduce RESULTS.md"; exit 1; }
"$W/trapbench" estate "$W/estate" >/dev/null && test -f "$W/estate/srv/orders-service/config/production.env"

echo "e2e OK in $(( $(date +%s) - start ))s"
