#!/usr/bin/env bash
# Tests install.sh against a local fake release (no network): happy path and a checksum mismatch.
set -euo pipefail
cd "$(dirname "$0")/.."
W="$(mktemp -d "${TMPDIR:-/tmp}/trapbench-install.XXXXXX")"
PID=""
cleanup() { [ -n "$PID" ] && kill "$PID" 2>/dev/null || true; rm -rf "$W"; }
trap cleanup EXIT

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m); case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
mkdir -p "$W/rel/v0.1.0"
go build -o "$W/trapbench" ./cmd/trapbench
tar -czf "$W/rel/v0.1.0/trapbench_0.1.0_${os}_${arch}.tar.gz" -C "$W" trapbench
(cd "$W/rel/v0.1.0" && { command -v sha256sum >/dev/null && sha256sum ./*.tar.gz || shasum -a 256 ./*.tar.gz; } | sed 's# \./# #' > checksums.txt)
PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
# Serves the fake release, and redirects /latest to /tag/v0.1.0 the way github.com does.
cat > "$W/serve.py" <<'PY'
import http.server, sys, functools
class H(http.server.SimpleHTTPRequestHandler):
    def do_HEAD(self):
        if self.path == "/latest":
            self.send_response(302); self.send_header("Location", "/tag/v0.1.0"); self.end_headers(); return
        if self.path.startswith("/tag/"):
            self.send_response(200); self.send_header("Content-Length", "0"); self.end_headers(); return
        super().do_HEAD()
    def log_message(self, *a): pass
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), functools.partial(H, directory=sys.argv[2])).serve_forever()
PY
python3 "$W/serve.py" "$PORT" "$W/rel" >/dev/null 2>&1 &
PID=$!
sleep 1

TRAPBENCH_DOWNLOAD_BASE="http://127.0.0.1:$PORT" TRAPBENCH_VERSION=v0.1.0 TRAPBENCH_INSTALL_DIR="$W/bin" sh ./install.sh
"$W/bin/trapbench" version >/dev/null

# No version given: the latest release comes from the releases/latest redirect, with no API call.
TRAPBENCH_DOWNLOAD_BASE="http://127.0.0.1:$PORT" TRAPBENCH_RELEASES_URL="http://127.0.0.1:$PORT" TRAPBENCH_INSTALL_DIR="$W/bin-latest" \
  sh ./install.sh > "$W/latest.out"
grep -q "Downloading trapbench 0.1.0" "$W/latest.out" || { cat "$W/latest.out"; echo "FAIL: latest release not resolved from the redirect"; exit 1; }
"$W/bin-latest/trapbench" version >/dev/null

echo "0000000000000000000000000000000000000000000000000000000000000000  trapbench_0.1.0_${os}_${arch}.tar.gz" > "$W/rel/v0.1.0/checksums.txt"
if TRAPBENCH_DOWNLOAD_BASE="http://127.0.0.1:$PORT" TRAPBENCH_VERSION=0.1.0 TRAPBENCH_INSTALL_DIR="$W/bin2" sh ./install.sh 2>"$W/err"; then
  echo "FAIL: install accepted a bad checksum"; exit 1
fi
grep -q "checksum mismatch" "$W/err" || { cat "$W/err"; exit 1; }
[ ! -e "$W/bin2/trapbench" ] || { echo "FAIL: binary installed despite bad checksum"; exit 1; }
echo "install.sh OK"
