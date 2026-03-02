#!/usr/bin/env bash
# OpenClaw one-command demo: starts openclawd (stub sandbox), runs full CLI flow, then exits.
# Works without root. Use OPENCLAW_USE_STUB_SANDBOX=1 for demo mode (no real process execution).
set -e
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

CONFIG_AGENTS="$REPO_ROOT/config/agents"
CONFIG_POLICIES="$REPO_ROOT/config/policies"
export OPENCLAW_AGENT_DIR="${OPENCLAW_AGENT_DIR:-$CONFIG_AGENTS}"
export OPENCLAW_POLICY_DIR="${OPENCLAW_POLICY_DIR:-$CONFIG_POLICIES}"
export OPENCLAW_HTTP_ADDR="${OPENCLAW_HTTP_ADDR:-127.0.0.1:8080}"
export OPENCLAW_DB_PATH="${OPENCLAW_DB_PATH:-$REPO_ROOT/openclaw.db}"
export OPENCLAW_USE_STUB_SANDBOX=1
export OPENCLAW_API_ADDR="${OPENCLAW_API_ADDR:-http://$OPENCLAW_HTTP_ADDR}"

mkdir -p "$CONFIG_AGENTS" "$CONFIG_POLICIES"
cp -n "$REPO_ROOT/examples/agents/"*.yaml "$CONFIG_AGENTS/" 2>/dev/null || true
cp -n "$REPO_ROOT/examples/policies/"*.yaml "$CONFIG_POLICIES/" 2>/dev/null || true

echo "=== OpenClaw one-command demo ==="

# Build control plane and CLI
echo "Building openclawd and openclaw..."
(cd control-plane && go build -o openclawd ./cmd/openclawd && go build -o openclaw ./cmd/openclaw)

OPENCLAWD="$REPO_ROOT/control-plane/openclawd"
OPENCLAW="$REPO_ROOT/control-plane/openclaw"

# Ensure OPENCLAW_ROOT points at repo for CLI init
export OPENCLAW_ROOT="$REPO_ROOT"
"$OPENCLAW" init 2>/dev/null || true

# Start daemon in background
echo "Starting openclawd (stub sandbox)..."
"$OPENCLAWD" &
DAEMON_PID=$!
cleanup() {
  kill $DAEMON_PID 2>/dev/null || true
  wait $DAEMON_PID 2>/dev/null || true
}
trap cleanup EXIT

# Wait for health
API="${OPENCLAW_HTTP_ADDR}"
for i in {1..30}; do
  if curl -s -f "http://$API/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 0.2
done
if ! curl -s -f "http://$API/healthz" >/dev/null 2>&1; then
  echo "openclawd failed to become healthy"
  exit 1
fi

echo ""
echo "--- openclaw health ---"
"$OPENCLAW" health

echo ""
echo "--- openclaw agent list ---"
"$OPENCLAW" agent list

echo ""
echo "--- openclaw run create --agent echo-agent ---"
RUN_OUT=$("$OPENCLAW" run create --agent echo-agent)
echo "$RUN_OUT"
RUN_ID=$(echo "$RUN_OUT" | grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4)
if [ -z "$RUN_ID" ]; then
  RUN_ID=$(echo "$RUN_OUT" | grep -oE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' | head -1)
fi

if [ -n "$RUN_ID" ]; then
  echo ""
  echo "--- openclaw run inspect $RUN_ID ---"
  "$OPENCLAW" run inspect "$RUN_ID"

  echo ""
  echo "--- openclaw events list (table) ---"
  "$OPENCLAW" events list --format table

  echo ""
  echo "--- openclaw run stop $RUN_ID ---"
  "$OPENCLAW" run stop "$RUN_ID"
else
  echo "Could not extract run ID from create output; skipping inspect/stop"
fi

echo ""
echo "--- openclaw cleanup (no runs old enough) ---"
"$OPENCLAW" cleanup --older-than-hours 24

echo ""
echo "--- openclaw events list (final) ---"
"$OPENCLAW" events list --format table

echo ""
echo "=== Demo complete ==="
