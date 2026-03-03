# Sandbox filesystem enforcement

The sandbox runtime enforces **real** filesystem containment for each run so the agent process cannot freely access the host filesystem.

## Mechanism

- **Per-run mount namespace** (`CLONE_NEWNS`): each run gets its own mount namespace so mount changes do not affect the host or other runs.
- **Chroot rootfs**: the process is chrooted into a minimal root (`.rootfs` under the run workspace) that contains only intentionally mounted paths.
- **Bind mounts**:
  - **Read-only** (host → rootfs): `/bin`, `/lib`, `/lib64` (if present), `/usr`. These allow the agent to execute binaries (e.g. `/bin/true`, `/usr/bin/env`) and load libraries without copying them; the agent **cannot write** to these.
  - **Read-write**: the **per-run workspace** is bind-mounted at `/workspace` inside the chroot. This is the **only writable path** the agent sees.

## What the agent sees

| Path inside chroot | Host source        | Writable? |
|--------------------|--------------------|-----------|
| `/`                | run’s `.rootfs`    | No (755 root) |
| `/bin`             | host `/bin`        | No (bind ro) |
| `/lib`             | host `/lib`        | No (bind ro) |
| `/lib64`           | host `/lib64`      | No (bind ro), if present |
| `/usr`             | host `/usr`        | No (bind ro) |
| `/workspace`       | run workspace dir  | **Yes** (bind rw) |

The agent’s working directory is `/workspace` (or `/workspace/<working_dir>` if set). It **cannot** read or write paths outside this view; host paths such as `/etc`, `/home`, or other runs’ workspaces are not visible.

## What is not enforced (this phase)

- **No per-path policy**: policy `filesystem.read` / `filesystem.write` lists are still enforced only at run creation by the control plane (workspace path must be allowed). The sandbox does not further restrict which subpaths under `/workspace` are read vs write; the whole `/workspace` is read-write.
- **No tmp isolation**: there is no dedicated `/tmp` inside the chroot; if the agent runs something that uses `/tmp`, it would need to be provided (e.g. a tmpfs mount) in a future phase.
- **No `/dev`**: `/dev` is not mounted in the chroot. Programs that require device nodes may fail; add a minimal `/dev` (e.g. null, zero, tty) in a later phase if needed.
- **No `/proc`**: `/proc` is not mounted. Processes that rely on `/proc` may fail; can be added later if required.

## Lifecycle and cleanup

- Rootfs dirs are created before the process is spawned; `.rootfs` is removed in `finalize_run` after the process exits (mount points only existed in the child’s namespace, so in the parent they are empty dirs).
- Run lifecycle (timeout, stop, cgroup cleanup, optional workspace cleanup) is unchanged.
