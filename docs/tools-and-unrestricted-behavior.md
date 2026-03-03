# Controlled tool calls vs unrestricted process behavior

OpenClaw distinguishes two ways agent code can act:

## Controlled tool calls

**Controlled tool calls** go through the **tool execution framework** and are:

- **Explicit**: The client (or agent driver) calls the API `POST /runs/{id}/tools/invoke` with a tool name and structured params.
- **Policy-checked**: The agent’s policy `tools.allowed` list is consulted; if the tool is not listed, the request is **denied** (HTTP 403) and a `tool.denied` event is emitted.
- **Logged**: Every invocation (allowed or denied) is recorded in the event store (`tool.invoked` or `tool.denied`) with run_id, agent_id, tool name, and result/error.
- **Structured**: Each tool has a defined name and input shape (see tool registry `GET /tools`). Examples: `filesystem.read_file`, `filesystem.write_file`, `process.exec`, `shell.exec`.
- **Deny-by-default**: In particular, `shell.exec` is denied unless the agent’s policy explicitly includes it in `tools.allowed`.

The sandbox executes only the operation requested (e.g. read a file under the run’s workspace, run a subprocess in the run’s chroot). Arbitrary syscalls from the agent process are **not** routed through this layer.

## Unrestricted process behavior

**Unrestricted process behavior** is whatever the **entrypoint process** does after the sandbox has started it via `StartRun`:

- The sandbox starts a single process (e.g. `/bin/true` or a script) in an isolated environment (mount namespace, chroot, cgroups, network namespace, dedicated user).
- That process can use any syscalls and file access **allowed by the kernel** within that environment (e.g. read/write under its chroot, use allowed binaries).
- None of that activity is “tool” calls: there is no per-action policy check or tool-invocation log for each read/write/exec inside the process.
- So: the **entrypoint** is the only “gate” that was policy-checked (e.g. `shell.exec` allowed for the run to start); once it is running, OpenClaw does not mediate each syscall or file access.

## Summary

| Aspect | Controlled tool calls | Unrestricted process (entrypoint) |
|--------|------------------------|-----------------------------------|
| Trigger | `POST /runs/{id}/tools/invoke` | `StartRun` (one process per run) |
| Policy | Per-tool allow list (`tools.allowed`) | Run creation (e.g. `shell.exec` for entrypoint) |
| Logging | Every invoke/deny → events | Run lifecycle events only |
| Scope | One tool at a time (read file, exec, etc.) | Full process behavior in sandbox |

Do not treat “the agent can do X in the sandbox” as “X is enforced by the tool framework.” Only actions requested via the tool invoke API are controlled and logged as tools.
