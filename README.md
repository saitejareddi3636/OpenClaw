# OpenClaw

**A working MVP of a secure agent runtime and control plane for Linux.** OpenClaw treats AI agents as managed, policy-constrained workloads: isolation, auditability, capability limits, and kill switches are implemented with Linux primitives and a control plane, not with prompts or best-effort wrappers.

---

## Overview

OpenClaw is a **secure agent runtime and control plane for Linux**. It is not a Linux distro, not a full “AI-native OS,” and not production-ready. It is a **proof-of-concept** that demonstrates how to run agent-like processes with real enforcement: mount-namespace and chroot-based filesystem containment, per-tool policy checks, deny-by-default tools (including `shell.exec`), and structured audit logging. The goal is to show that **agent security cannot rely on prompts alone** and that **control-plane checks are not enough without kernel/runtime enforcement**.

---

## Why this project exists

- **Agents need real boundaries.** Many agent frameworks assume “the model will follow instructions.” In practice, agents execute code, call tools, and access the filesystem. Without OS- and runtime-level isolation and policy, one misconfiguration or prompt bypass can lead to full host access.
- **Policy and sandboxing must be separate.** Policy answers “what is this agent allowed to do?”; the sandbox answers “what can this process actually do?” If only the control plane checks policy and the runtime does not enforce it, the system is insecure.
- **OpenClaw explores the minimal stack** that combines a control plane (manifests, policies, events, API), a real sandbox (mount namespace, chroot, cgroups, network namespace, dedicated user), and a controlled tool layer (registry, policy checks, invocation logging) so that “allowed” and “denied” are enforced, not just recorded.

---

## Current project status

- **MVP, not production.** OpenClaw is suitable for local demos, experiments, and as a reference for secure agent infrastructure. It is not feature-complete, not hardened for multi-tenant or hostile environments, and not a replacement for full container or VM isolation.
- **Linux-only sandbox.** The Rust sandbox runtime builds and runs only on Linux (cgroups v2, namespaces). The Go control plane and CLI run anywhere; with `OPENCLAW_USE_STUB_SANDBOX=1` you can run the full API/CLI flow without the real sandbox (no root, no Linux required for that mode).
- **Single agent user.** All runs use one dedicated Unix user (e.g. `openclaw-agent`). Per-agent UID isolation is not implemented.

---

## What is already built

- **Control plane (Go):** HTTP API, agent and policy loaders (YAML), run lifecycle (create, stop, status), event store (SQLite), run persistence, stub and Unix-socket sandbox client.
- **CLI:** `openclaw` for health, init, agent list/inspect, policy list, run create/inspect/stop, events list (table or JSON), cleanup (workspace cleanup for terminal runs).
- **Sandbox runtime (Rust, Linux):** Per-run workspace, cgroups v2 (CPU, memory, PIDs), network namespace (no outbound in MVP), timeout and SIGTERM/SIGKILL, **per-run mount namespace and chroot** with bind-mounted read-only host paths and a single writable workspace.
- **Policy at run creation:** Policy must exist; `network.allow_outbound` must be false; workspace path must be in policy `filesystem.read` and `filesystem.write`; `shell.exec` must be in `tools.allowed` or the run is denied.
- **Tool execution framework:** Tool registry (`filesystem.read_file`, `filesystem.write_file`, `filesystem.delete_file`, `process.exec`, `shell.exec`), per-tool policy check, invocation logging (allowed and denied), `POST /runs/:id/tools/invoke` API. Sandbox implements these tools (path under workspace for FS tools; subprocess in run chroot for exec/shell).
- **Restart recovery:** On startup, runs that were “running” but no longer exist in the sandbox are marked failed (stale-after-restart).
- **One-command demo:** `scripts/demo.sh` runs the control plane with stub sandbox and exercises health, agents, run create, events, cleanup.

---

## Real security / enforcement that exists today

- **Filesystem containment (in the sandbox):** Each run gets its own mount namespace and chroot. Only `/bin`, `/lib`, `/lib64`, `/usr` (read-only) and the per-run workspace (read-write) are visible. The agent process cannot read or write host paths outside that view.
- **Tool deny-by-default:** Tools are allowed only if listed in the agent’s `tools.allowed` policy. `shell.exec` is explicitly deny-by-default; runs that need it must list it.
- **Policy checks at run creation:** No run starts without a policy; workspace path must be allowed; outbound network is disallowed in policy.
- **Tool invocations are policy-checked and logged:** Every call to `POST .../tools/invoke` is checked against `tools.allowed`; denied calls return 403 and emit `tool.denied`; allowed calls are executed in the sandbox and emit `tool.invoked`.
- **No outbound network (MVP):** Network namespace is unshared with no interfaces; agents cannot reach the network.

---

## What is not enforced yet

- **Entrypoint process is not tool-mediated.** The process started by `StartRun` (e.g. a script or binary) can do anything the kernel allows inside its chroot. Only actions requested via the **tool invoke API** are policy-checked and logged as tools. Syscalls from the entrypoint are not routed through the tool layer.
- **Per-path filesystem policy under `/workspace`:** Policy `filesystem.read`/`write` are enforced only at run creation (workspace path). The sandbox does not restrict which subpaths under `/workspace` are read vs write.
- **Per-agent UID isolation:** All agents share one Unix user. A bug or escape in one run could affect others at the same UID.
- **Seccomp:** No syscall filtering; the agent process can use any syscall allowed by the kernel in its environment.
- **Approval workflows, model integration, dashboard:** Not built.

---

## Architecture overview

- **Control plane (openclawd):** Loads agent manifests and policies from config dirs, exposes REST API (health, agents, policies, runs, events, tools, cleanup). Talks to the sandbox over a Unix socket (or uses a stub client when `OPENCLAW_USE_STUB_SANDBOX=1`).
- **Sandbox (openclaw-sandbox):** Runs as root on Linux. For each run: creates workspace under `OPENCLAW_RUN_ROOT`, sets up per-run mount namespace and chroot (minimal rootfs with bind mounts), drops to a dedicated agent user, starts the entrypoint process, applies cgroups and network isolation. Handles `StartRun`, `StopRun`, `GetRunStatus`, `CleanupWorkspace`, `ExecuteTool`.
- **CLI (openclaw):** Calls the control-plane API for init, health, agents, runs, events, cleanup.
- **Events:** Stored in SQLite; every run lifecycle change, policy deny, and tool invoke/deny is recorded.

---

## Repository structure

```
control-plane/          # Go
  cmd/openclawd/        # Daemon
  cmd/openclaw/         # CLI
  internal/
    agents/             # Manifest loader, registry
    api/                # HTTP router
    events/             # Event store
    policy/             # Policy loader, ToolAllowed, FilesystemAllowed
    runs/               # Run store, service (CreateRun, InvokeTool, …)
    sandbox/            # Stub + Unix sandbox client
    store/              # SQLite migrations, run persistence
    tools/              # Tool registry
  tests/                # Integration tests
sandbox-runtime/        # Rust (Linux only)
  src/main.rs           # Linux gate
  src/linux.rs          # RPC server, workspace, cgroups, mount ns, chroot, tools
docs/
  demo-guide.md
  sandbox-filesystem-enforcement.md
  tools-and-unrestricted-behavior.md
examples/
  agents/               # Sample manifests
  policies/             # Sample policies
scripts/
  demo.sh               # One-command demo (stub sandbox)
```

---

## How to run it locally

**Option A – One-command demo (no root, stub sandbox):**

```bash
./scripts/demo.sh
```

This builds the control plane and CLI, starts the daemon with `OPENCLAW_USE_STUB_SANDBOX=1`, and runs health, agent list, run create, events, cleanup. No real process is executed in the sandbox.

**Option B – With real sandbox (Linux, root for sandbox):**

1. Build: `cd control-plane && go build -o openclawd ./cmd/openclawd && go build -o openclaw ./cmd/openclaw && cd ..` and `cd sandbox-runtime && cargo build --release && cd ..`
2. Create `openclaw-agent` user: `useradd -r -s /bin/false openclaw-agent`
3. Config: `openclaw init` (or copy `examples/agents` and `examples/policies` into `config/agents` and `config/policies`), set `OPENCLAW_AGENT_DIR`, `OPENCLAW_POLICY_DIR`, `OPENCLAW_HTTP_ADDR`, etc.
4. Terminal 1: `sudo ./sandbox-runtime/target/release/openclaw-sandbox`
5. Terminal 2: `./control-plane/openclawd`
6. Terminal 3: `openclaw health`, `openclaw agent list`, `openclaw run create --agent echo-agent`, etc.

See `docs/demo-guide.md` for full steps.

---

## Example flow / demo flow

1. `openclaw health` – check API.
2. `openclaw agent list` – list loaded agents.
3. `openclaw run create --agent echo-agent` – create a run (policy must allow `shell.exec` and workspace path).
4. `openclaw run inspect <run-id>` – run status.
5. `POST /runs/<run-id>/tools/invoke` with `{"tool": "filesystem.read_file", "params": {"path": "foo.txt"}}` – controlled tool call (policy must allow that tool).
6. `openclaw events list --format table` – audit log.
7. `openclaw run stop <run-id>` – stop run.
8. `openclaw cleanup --older-than-hours 24` – clean old workspaces.

---

## Limitations

- **Not a distro.** OpenClaw is a runtime and control plane that run on an existing Linux system. It does not ship a kernel or base image.
- **Entrypoint is not tool-only.** The process started for a run can do anything allowed in its chroot; only explicit tool invocations via the API are policy-checked and logged.
- **Single agent user.** No per-agent UID; no seccomp; no `/dev` or `/proc` in chroot (some programs may fail).
- **Stub mode is for demo only.** With stub sandbox, no real isolation or tool execution; policy and logging still apply.

---

## Next steps

- Per-agent UID isolation; optional seccomp profile; minimal `/dev` and `/tmp` in chroot.
- Stronger alignment between entrypoint and tool layer (e.g. entrypoint that only executes tool requests).
- Stricter input validation for tools; more tools if needed.
- Production hardening: auth, TLS, rate limits, and operational runbooks.

---

## Insights gained from this project

- **Agent security cannot rely on prompts alone.** Once an agent can execute code or call tools, any “don’t do X” in the prompt can be bypassed. Enforcement must be in the runtime and OS: what the process can see (filesystem, network) and what it is allowed to do (policy-checked tools, deny-by-default).
- **OS primitives matter for AI systems.** Mount namespaces, chroot, cgroups, and user separation are the same primitives used for containers and sandboxes. Using them for agent workloads gives real isolation instead of “trust the model.”
- **Sandboxing and policy must be separate concepts.** Policy defines *what* is allowed; the sandbox defines *what* is possible. If only the control plane checks policy and the runtime does not enforce it, the system is insecure. OpenClaw keeps policy in the control plane and enforcement in the sandbox (e.g. filesystem view, tool execution).
- **Control-plane checks are not enough without kernel/runtime enforcement.** Checking “is this path allowed?” in the API is useless if the process can still open any path. The sandbox must restrict the filesystem view (e.g. chroot, bind mounts) so that disallowed paths are not reachable.
- **Secure agent infrastructure is a real systems problem.** It requires process isolation, resource limits, auditability, and clear boundaries between “allowed” and “denied.” That is systems and OS work, not only ML or prompt engineering.

---

## What we learned while building it

- **Biggest gaps in current agent stacks:** Many stacks focus on model APIs and tool “registries” but do not enforce tool execution in a sandbox or log every invocation. Policy is often “best effort” or only at the application layer. OpenClaw showed that a minimal but real path is possible: a small control plane + a Linux sandbox + a deny-by-default tool layer.
- **Where Linux primitives are useful:** Mount namespaces and chroot gave real filesystem containment without implementing a custom filesystem. Cgroups gave CPU/memory limits. A single dedicated user and network namespace closed obvious escape paths. These are well-understood building blocks.
- **What was harder than expected:** Making the boundary between “controlled tool calls” and “unrestricted entrypoint” clear and honest. It is easy to imply that all agent actions go through the tool layer; in our design they do not. Documenting that clearly was important.
- **What is still missing for production-grade:** Auth and TLS, per-agent UID, seccomp, richer policy (e.g. per-path under workspace), and operational tooling (metrics, alerts, recovery). The MVP is a foundation, not a finished product.
- **How the project evolved:** It started from the idea of an “AI-native” or agent-focused environment. It became a **practical Linux runtime MVP**: a control plane that loads config and policy, a sandbox that enforces a restricted view and runs tools, and a clear split between what is enforced today and what is future work. That shift made the project shippable and honest.

---

## Why this project matters

OpenClaw demonstrates that **secure agent runtimes are feasible** with existing OS and systems techniques. It does not solve all problems, but it shows a path: policy in the control plane, enforcement in the sandbox, tools deny-by-default and logged, and filesystem containment that is real, not simulated. For engineers and researchers building agent infrastructure, it can serve as a reference for what “actually enforced” means and why it matters.

---

## Contribution / collaboration

- OpenClaw is an open-source MVP. Contributions that improve clarity, correctness, or security (within the current scope) are welcome.
- Please open an issue before large feature work. Keep the project honest: do not claim enforcement or features that are not implemented.
- When contributing, ensure tests pass and that docs reflect the current behavior (controlled vs unrestricted, what is enforced and what is not).
