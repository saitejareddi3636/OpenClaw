# OpenClaw MVP demo guide

## Prerequisites

- Linux (Ubuntu/Debian recommended) with cgroups v2 and namespaces
- Go 1.21+ and Rust toolchain
- Dedicated user `openclaw-agent` (e.g. `useradd -r -s /bin/false openclaw-agent`)
- Sandbox runtime must run as root to setuid to `openclaw-agent`

## Build

```bash
# Control plane and CLI
cd control-plane && go build -o openclawd ./cmd/openclawd && go build -o openclaw ./cmd/openclaw && cd ..

# Sandbox runtime (Linux only)
cd sandbox-runtime && cargo build --release && cd ..
```

## Setup config

```bash
mkdir -p config/agents config/policies
cp examples/agents/*.yaml config/agents/
cp examples/policies/*.yaml config/policies/
export OPENCLAW_AGENT_DIR=$PWD/config/agents
export OPENCLAW_POLICY_DIR=$PWD/config/policies
```

Or run `openclaw init` to create dirs and copy examples (if implemented).

## Run

1. **Terminal 1 – Sandbox runtime (as root):**
   ```bash
   sudo ./sandbox-runtime/target/release/openclaw-sandbox
   ```

2. **Terminal 2 – Control plane:**
   ```bash
   ./control-plane/openclawd
   ```

3. **Terminal 3 – CLI:**
   ```bash
   openclaw health
   openclaw agent list
   openclaw run create --agent echo-agent
   openclaw run inspect <run-id>
   openclaw events list
   openclaw run stop <run-id>
   ```

## Demo flow

1. `openclaw health` – check API is up
2. `openclaw agent list` – list loaded agents from config
3. `openclaw run create --agent echo-agent` – create a run (starts process in sandbox)
4. `openclaw run inspect <id>` – show run state, PID, workspace, exit code
5. `openclaw events list` – show audit trail
6. `openclaw run stop <id>` – stop a running run

Runs and events are persisted in SQLite (`openclaw.db` by default).
