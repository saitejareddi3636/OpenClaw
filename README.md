# OpenClaw

OpenClaw is a secure agent runtime + control plane for Linux: it treats agents as managed, policy-constrained workloads with isolation, auditability, capability limits, and kill switches.

## Repo layout

- `control-plane/`: Go daemon (`openclawd`) + CLI (`openclaw`)
- `sandbox-runtime/`: Rust sandbox runtime (`openclaw-sandbox`, Linux-only)
- `examples/`: sample agent manifests + policies
- `scripts/demo.sh`: one-command demo (stub sandbox; no root required)
- `docs/demo-guide.md`: Linux sandbox demo guide

## Quickstart (no root; stub sandbox)

```bash
./scripts/demo.sh
```

This runs the control plane in **stub sandbox mode** (`OPENCLAW_USE_STUB_SANDBOX=1`) so you can demo the API/CLI flow without starting real processes.

## Linux sandbox demo (real process execution)

See `docs/demo-guide.md`.

## Policy notes

- Outbound network is disabled in MVP (`network.allow_outbound: false`).
- `shell.exec` is **deny-by-default**: runs are denied unless `tools.allowed` includes `shell.exec`.
- Workspace filesystem access is enforced at run start by checking the agent `workspace.path` against policy `filesystem.read` and `filesystem.write`.
