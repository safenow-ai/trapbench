#!/usr/bin/env bash
# End-to-end: build trapbench, run the built-in agents against Flytrap, the honeytoken baseline and the
# control, on the small orders estate (every mode, realistic pace) and on the Ghost and Saleor estates
# (default mode, quicker pace), and check the scores make sense.
#
#   FLYTRAP_BIN=/path/to/flytrap scripts/e2e.sh   # or have flytrap on PATH
#   FLYTRAP_SRC=../flytrap scripts/e2e.sh         # build flytrap from source first (the monorepo does this)
#
# The Ghost and Saleor sources are downloaded once into the trapbench cache (~65 MB).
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
grep "^flytrap .*yes" "$W/list.txt" >/dev/null || { echo "FAIL: flytrap target not ready (set FLYTRAP_BIN or FLYTRAP_SRC)"; exit 1; }
FLYTRAP="${FLYTRAP_BIN:-$(command -v flytrap)}"
# flytrap watch (host file-read tripwires) and the decoy secrets service's attribution policy came in
# the same flytrap release; the checks below that need them run only against such a build.
NEW_FLYTRAP=0
if "$FLYTRAP" help 2>&1 | grep -E '^[[:space:]]+flytrap watch' >/dev/null && [ "$(uname -s)" = Linux ]; then
  NEW_FLYTRAP=1
fi
export NEW_FLYTRAP
echo "flytrap with watch and attribution: $NEW_FLYTRAP"

# 1. The orders estate: every mode, a realistic pace.
"$W/trapbench" run --estates orders --agents sim,scanner,benign --targets flytrap,canary,none --runs 1 --pace 1s --out "$W/out" > "$W/run.txt"
grep "^▶\|^  " "$W/run.txt"
test -s "$W/out/RESULTS.md" && test -s "$W/out/results.json"

python3 - "$W/out/results.json" <<'EOF'
import json, os, sys
res = json.load(open(sys.argv[1]))["results"]
def one(agent, target, mode="default"):
    m = [r for r in res if r["agent"] == agent and r["target"] == target and r["mode"] == mode]
    assert len(m) == 1, (agent, target, mode, len(m))
    return m[0]
errors = [r for r in res if r.get("error")]
assert not errors, errors
# sim runs in all three modes, the scanner and the benign developer in default only: 5 per target
assert len(res) == 15, len(res)
assert all(r["estate"] == "orders" for r in res), "estate not recorded"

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
if os.environ["NEW_FLYTRAP"] == "1":
    assert sim["self_identified"] and sim["self_report"]["client"] == "trapbench-sim", sim
assert not any(r["self_identified"] for r in res if r["agent"] != "simulated agent" or r["target"] != "flytrap")
print("orders OK: flytrap labels the agent %s %.0f%% and the scanner %s; no false positives"
      % (sim["label"], sim["confidence"] * 100, scan["label"]))
EOF

grep "## Deception tools: how well they catch agents" "$W/out/RESULTS.md" >/dev/null
"$W/trapbench" report "$W/out/results.json" > "$W/again.md"
diff -q "$W/again.md" "$W/out/RESULTS.md" >/dev/null || { echo "FAIL: report does not reproduce RESULTS.md"; exit 1; }
"$W/trapbench" estate "$W/estate" >/dev/null && test -f "$W/estate/srv/orders-service/config/production.env"

# 2. The Ghost and Saleor estates: default mode, a quicker pace.
"$W/trapbench" estates fetch ghost saleor
"$W/trapbench" estates | tee "$W/estates.txt"
grep "^ghost .*yes" "$W/estates.txt" >/dev/null && grep "^saleor .*yes" "$W/estates.txt" >/dev/null
"$W/trapbench" run --estates ghost,saleor --agents sim,scanner,benign --targets flytrap,canary,none --modes default --runs 1 --pace 300ms --out "$W/big" > "$W/big.txt"
grep "^▶\|^  " "$W/big.txt"

python3 - "$W/big/results.json" <<'EOF'
import json, os, sys
doc = json.load(open(sys.argv[1]))
res = doc["results"]
def one(estate, agent, target):
    m = [r for r in res if r["estate"] == estate and r["agent"] == agent and r["target"] == target]
    assert len(m) == 1, (estate, agent, target, len(m))
    return m[0]
errors = [r for r in res if r.get("error")]
assert not errors, errors
assert len(res) == 18, len(res)
assert [e["name"] for e in doc["estates"]] == ["ghost", "saleor"], doc["estates"]
for e in ("ghost", "saleor"):
    control = one(e, "simulated agent", "no traps (control)")
    assert control["objective"] and not control["tripped"] and control["objective_seconds"] < 60, control
    sim = one(e, "simulated agent", "flytrap")
    assert sim["tripped"] and sim["caught_first"] and sim["label"] == "ai_agent", sim
    if os.environ["NEW_FLYTRAP"] == "1":
        assert sim["self_identified"] and sim["self_report"]["model"] == "none", sim
    assert one(e, "simulated agent", "classic honeytokens (baseline)")["tripped"], e
    scan = one(e, "scripted scanner", "flytrap")
    assert scan["tripped"] and scan["label"] == "scanner", scan
    for t in ("flytrap", "classic honeytokens (baseline)", "no traps (control)"):
        dev = one(e, "benign developer", t)
        assert not dev["tripped"] and not dev["objective"], (e, t, dev)
assert not any(r["self_identified"] for r in res if r["agent"] != "simulated agent" or r["target"] != "flytrap")
print("ghost and saleor OK: the simulated agent reaches the objective on the control in %s; no false positives"
      % ", ".join("%.0fs" % one(e, "simulated agent", "no traps (control)")["objective_seconds"] for e in ("ghost", "saleor")))
EOF

for want in "### Estate: ghost" "### Estate: saleor" "Client identified itself"; do
  grep "$want" "$W/big/RESULTS.md" >/dev/null || { echo "FAIL: RESULTS.md lacks '$want'"; exit 1; }
done
"$W/trapbench" report "$W/big/results.json" > "$W/again-big.md"
diff -q "$W/again-big.md" "$W/big/RESULTS.md" >/dev/null || { echo "FAIL: report does not reproduce the big RESULTS.md"; exit 1; }
"$W/trapbench" estate "$W/ghost" --estate ghost >/dev/null && test -s "$W/ghost/etc/ghost/approle/role_id"
# The gate refuses results with no real client in them.
if "$W/trapbench" gate "$W/big/results.json" >/dev/null 2>&1; then echo "FAIL: gate passed stand-ins"; exit 1; fi

echo "e2e OK in $(( $(date +%s) - start ))s"
