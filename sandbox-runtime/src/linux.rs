use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    fs,
    io::{BufRead, BufReader, Write},
    os::unix::net::{UnixListener, UnixStream},
    os::unix::process::CommandExt,
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::{Arc, Mutex},
    thread,
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use std::os::unix::ffi::OsStrExt;
use std::os::unix::fs::PermissionsExt;

// Linux mount flags (avoid extra deps; from linux/mount.h)
const MS_RDONLY: libc::c_ulong = 1;
const MS_BIND: libc::c_ulong = 4096;
const MS_REC: libc::c_ulong = 16384;
const MS_PRIVATE: libc::c_ulong = 1 << 18;

#[derive(Debug, Serialize, Deserialize)]
struct RpcRequest {
    id: String,
    method: String,
    params: serde_json::Value,
}

#[derive(Debug, Serialize, Deserialize)]
struct RpcError {
    code: i32,
    message: String,
}

#[derive(Debug, Serialize, Deserialize)]
struct RpcResponse {
    id: String,
    result: Option<serde_json::Value>,
    error: Option<RpcError>,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct StartRunRequest {
    pub run_id: String,
    pub agent_id: String,
    pub command: Vec<String>,
    pub working_dir: Option<String>,
    pub env: Option<HashMap<String, String>>,
    pub cpu_cores: f64,
    pub memory_mb: i64,
    pub max_runtime_sec: i64,
    pub pids_max: Option<i64>,
    pub cleanup_workspace: Option<bool>,
    pub disable_network: Option<bool>,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct StartRunResponse {
    pub sandbox_id: String,
    pub pid: i32,
    pub workspace_path: String,
    pub cgroup_path: Option<String>,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct StopRunRequest {
    pub run_id: String,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct StopRunResponse {
    pub stopped: bool,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct CleanupWorkspaceRequest {
    pub agent_id: String,
    pub run_id: String,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct CleanupWorkspaceResponse {
    pub cleaned: bool,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct ExecuteToolRequest {
    pub run_id: String,
    pub agent_id: String,
    pub tool: String,
    #[serde(default)]
    pub params: serde_json::Value,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct GetRunStatusRequest {
    pub run_id: String,
}

#[derive(Debug, Serialize, Deserialize, Clone)]
pub struct GetRunStatusResponse {
    pub run_id: String,
    pub sandbox_id: String,
    pub state: String,
    pub pid: Option<i32>,
    pub exit_code: Option<i32>,
    pub started_at_unix_ms: Option<u64>,
    pub stopped_at_unix_ms: Option<u64>,
    pub workspace_path: Option<String>,
    pub failure_reason: Option<String>,
}

#[derive(Debug, Clone)]
struct RunRecord {
    run_id: String,
    sandbox_id: String,
    pid: i32,
    started_at_unix_ms: u64,
    stopped_at_unix_ms: Option<u64>,
    exit_code: Option<i32>,
    state: RunState,
    workspace_path: String,
    cgroup_path: Option<String>,
    failure_reason: Option<String>,
    cleanup_workspace: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum RunState {
    Running,
    Stopped,
    Exited,
    Failed,
    TimedOut,
}

impl RunState {
    fn as_str(&self) -> &'static str {
        match self {
            RunState::Running => "running",
            RunState::Stopped => "stopped",
            RunState::Exited => "exited",
            RunState::Failed => "failed",
            RunState::TimedOut => "timed_out",
        }
    }
}

#[derive(Clone)]
struct ServerConfig {
    socket_path: PathBuf,
    run_root: PathBuf,
    agent_user: String,
    default_pids_max: i64,
}

#[derive(Clone)]
struct ServerState {
    cfg: ServerConfig,
    runs: Arc<Mutex<HashMap<String, RunRecord>>>,
}

pub fn main() {
    let cfg = ServerConfig {
        socket_path: PathBuf::from(env_or("OPENCLAW_SANDBOX_SOCKET", "/tmp/openclaw-sandbox.sock")),
        run_root: PathBuf::from(env_or("OPENCLAW_RUN_ROOT", "/tmp/openclaw/runs")),
        agent_user: env_or("OPENCLAW_AGENT_USER", "openclaw-agent"),
        default_pids_max: env_or("OPENCLAW_PIDS_MAX", "64")
            .parse::<i64>()
            .unwrap_or(64),
    };

    if let Some(parent) = cfg.socket_path.parent() {
        let _ = fs::create_dir_all(parent);
    }
    let _ = fs::remove_file(&cfg.socket_path);

    println!(
        "openclaw-sandbox starting: socket={} run_root={} agent_user={}",
        cfg.socket_path.display(),
        cfg.run_root.display(),
        cfg.agent_user
    );

    let listener = UnixListener::bind(&cfg.socket_path).unwrap_or_else(|e| {
        eprintln!("failed to bind unix socket {}: {}", cfg.socket_path.display(), e);
        std::process::exit(1);
    });

    let state = ServerState {
        cfg,
        runs: Arc::new(Mutex::new(HashMap::new())),
    };

    for stream in listener.incoming() {
        match stream {
            Ok(stream) => {
                let st = state.clone();
                thread::spawn(move || handle_connection(st, stream));
            }
            Err(e) => eprintln!("accept error: {}", e),
        }
    }
}

fn handle_connection(state: ServerState, stream: UnixStream) {
    let cloned = match stream.try_clone() {
        Ok(s) => s,
        Err(_) => return,
    };
    let reader = BufReader::new(cloned);
    let mut writer = stream;

    for line in reader.lines() {
        let line = match line {
            Ok(l) => l,
            Err(_) => return,
        };
        if line.trim().is_empty() {
            continue;
        }

        let req: RpcRequest = match serde_json::from_str(&line) {
            Ok(r) => r,
            Err(e) => {
                let resp = RpcResponse {
                    id: "unknown".to_string(),
                    result: None,
                    error: Some(RpcError {
                        code: -32700,
                        message: format!("parse error: {}", e),
                    }),
                };
                let _ = write_response(&mut writer, &resp);
                continue;
            }
        };

        let resp = dispatch(&state, req);
        let _ = write_response(&mut writer, &resp);
    }
}

fn dispatch(state: &ServerState, req: RpcRequest) -> RpcResponse {
    match req.method.as_str() {
        "StartRun" => match serde_json::from_value::<StartRunRequest>(req.params) {
            Ok(params) => match handle_start_run(state, params) {
                Ok(r) => RpcResponse {
                    id: req.id,
                    result: Some(serde_json::to_value(r).unwrap()),
                    error: None,
                },
                Err(e) => RpcResponse {
                    id: req.id,
                    result: None,
                    error: Some(RpcError { code: 1, message: e }),
                },
            },
            Err(e) => RpcResponse {
                id: req.id,
                result: None,
                error: Some(RpcError {
                    code: 2,
                    message: format!("invalid params: {}", e),
                }),
            },
        },
        "StopRun" => match serde_json::from_value::<StopRunRequest>(req.params) {
            Ok(params) => match handle_stop_run(state, params) {
                Ok(r) => RpcResponse {
                    id: req.id,
                    result: Some(serde_json::to_value(r).unwrap()),
                    error: None,
                },
                Err(e) => RpcResponse {
                    id: req.id,
                    result: None,
                    error: Some(RpcError { code: 1, message: e }),
                },
            },
            Err(e) => RpcResponse {
                id: req.id,
                result: None,
                error: Some(RpcError {
                    code: 2,
                    message: format!("invalid params: {}", e),
                }),
            },
        },
        "CleanupWorkspace" => match serde_json::from_value::<CleanupWorkspaceRequest>(req.params) {
            Ok(params) => match handle_cleanup_workspace(state, params) {
                Ok(r) => RpcResponse {
                    id: req.id,
                    result: Some(serde_json::to_value(r).unwrap()),
                    error: None,
                },
                Err(e) => RpcResponse {
                    id: req.id,
                    result: None,
                    error: Some(RpcError { code: 1, message: e }),
                },
            },
            Err(e) => RpcResponse {
                id: req.id,
                result: None,
                error: Some(RpcError {
                    code: 2,
                    message: format!("invalid params: {}", e),
                }),
            },
        },
        "GetRunStatus" => match serde_json::from_value::<GetRunStatusRequest>(req.params) {
            Ok(params) => match handle_get_status(state, params) {
                Ok(r) => RpcResponse {
                    id: req.id.clone(),
                    result: Some(serde_json::to_value(r).unwrap()),
                    error: None,
                },
                Err(e) => RpcResponse {
                    id: req.id,
                    result: None,
                    error: Some(RpcError { code: 1, message: e }),
                },
            },
            Err(e) => RpcResponse {
                id: req.id,
                result: None,
                error: Some(RpcError {
                    code: 2,
                    message: format!("invalid params: {}", e),
                }),
            },
        },
        "ExecuteTool" => match serde_json::from_value::<ExecuteToolRequest>(req.params) {
            Ok(params) => match handle_execute_tool(state, params) {
                Ok(r) => RpcResponse {
                    id: req.id,
                    result: Some(r),
                    error: None,
                },
                Err(e) => RpcResponse {
                    id: req.id,
                    result: None,
                    error: Some(RpcError { code: 1, message: e }),
                },
            },
            Err(e) => RpcResponse {
                id: req.id,
                result: None,
                error: Some(RpcError {
                    code: 2,
                    message: format!("invalid params: {}", e),
                }),
            },
        },
        _ => RpcResponse {
            id: req.id,
            result: None,
            error: Some(RpcError {
                code: -32601,
                message: "method not found".to_string(),
            }),
        },
    }
}

fn write_response(writer: &mut UnixStream, resp: &RpcResponse) -> std::io::Result<()> {
    let s = serde_json::to_string(resp).unwrap();
    writer.write_all(s.as_bytes())?;
    writer.write_all(b"\n")?;
    writer.flush()?;
    Ok(())
}

/// Creates .rootfs/bin, lib, lib64, usr, workspace under rootfs; rootfs is root-owned 755
/// so after chroot the root "/" is not writable by the agent.
fn create_rootfs_dirs(rootfs: &Path) -> Result<(), String> {
    for sub in ["bin", "lib", "lib64", "usr", "workspace"] {
        fs::create_dir_all(rootfs.join(sub)).map_err(|e| format!("mkdir {}: {}", sub, e))?;
    }
    chown_recursive(rootfs, 0, 0)?;
    #[allow(clippy::cast_possible_truncation)]
    for entry in fs::read_dir(rootfs).map_err(|e| e.to_string())? {
        let e = entry.map_err(|e| e.to_string())?;
        if e.path().is_dir() {
            let mut perms = e.metadata().map_err(|e| e.to_string())?.permissions();
            perms.set_mode(0o755);
            fs::set_permissions(e.path(), perms).map_err(|e| e.to_string())?;
        }
    }
    let mut root_perms = fs::metadata(rootfs).map_err(|e| e.to_string())?.permissions();
    root_perms.set_mode(0o755);
    fs::set_permissions(rootfs, root_perms).map_err(|e| e.to_string())?;
    Ok(())
}

/// Sets up per-run mount namespace: bind-mount host /bin,/lib,/lib64,/usr read-only,
/// workspace read-write, then chroot into rootfs and chdir to /workspace (or /workspace/<working_dir).
/// Call from child process (pre_exec). Agent only sees these paths; host rest is invisible.
unsafe fn setup_chroot_rootfs(workspace_path: &Path, working_dir: Option<&str>) -> Result<(), String> {
    use std::ffi::CString;
    let rootfs = workspace_path.join(".rootfs");

    // Make our mount changes private so they don't propagate to the host.
    let none = CString::new("none").map_err(|_| "CString none")?;
    let root = CString::new("/").map_err(|_| "CString root")?;
    if libc::mount(
        none.as_ptr(),
        root.as_ptr(),
        std::ptr::null(),
        MS_REC | MS_PRIVATE,
        std::ptr::null(),
    ) != 0
    {
        return Err(format!("mount(MS_PRIVATE): {}", std::io::Error::last_os_error()));
    }

    let bind_ro = |host: &str, guest: &Path| -> Result<(), String> {
        let h = CString::new(host).map_err(|_| "CString host")?;
        let g = CString::new(guest.as_os_str().as_bytes()).map_err(|_| "CString guest")?;
        if libc::mount(
            h.as_ptr(),
            g.as_ptr(),
            none.as_ptr(),
            MS_BIND | MS_RDONLY,
            std::ptr::null(),
        ) != 0
        {
            Err(format!("bind ro {} -> {:?}: {}", host, guest, std::io::Error::last_os_error()))
        } else {
            Ok(())
        }
    };

    let bind_rw = |source: &Path, target: &Path| -> Result<(), String> {
        let s = CString::new(source.as_os_str().as_bytes()).map_err(|_| "CString source")?;
        let t = CString::new(target.as_os_str().as_bytes()).map_err(|_| "CString target")?;
        if libc::mount(
            s.as_ptr(),
            t.as_ptr(),
            none.as_ptr(),
            MS_BIND,
            std::ptr::null(),
        ) != 0
        {
            Err(format!(
                "bind rw {:?} -> {:?}: {}",
                source,
                target,
                std::io::Error::last_os_error()
            ))
        } else {
            Ok(())
        }
    };

    bind_ro("/bin", &rootfs.join("bin"))?;
    bind_ro("/lib", &rootfs.join("lib"))?;
    if Path::new("/lib64").exists() {
        let _ = bind_ro("/lib64", &rootfs.join("lib64"));
    }
    bind_ro("/usr", &rootfs.join("usr"))?;
    bind_rw(workspace_path, &rootfs.join("workspace"))?;

    let rootfs_c = CString::new(rootfs.as_os_str().as_bytes()).map_err(|_| "CString rootfs")?;
    if libc::chroot(rootfs_c.as_ptr()) != 0 {
        return Err(format!("chroot: {}", std::io::Error::last_os_error()));
    }
    let cwd = match working_dir {
        Some(wd) if !wd.is_empty() => format!("/workspace/{}", wd.trim_start_matches('/')),
        _ => "/workspace".to_string(),
    };
    let cwd_c = CString::new(cwd).map_err(|_| "CString cwd")?;
    if libc::chdir(cwd_c.as_ptr()) != 0 {
        return Err(format!("chdir {}: {}", cwd, std::io::Error::last_os_error()));
    }
    Ok(())
}

fn handle_start_run(state: &ServerState, req: StartRunRequest) -> Result<StartRunResponse, String> {
    if req.command.is_empty() {
        return Err("command must be non-empty".to_string());
    }
    if req.cpu_cores <= 0.0 {
        return Err("cpu_cores must be > 0".to_string());
    }
    if req.memory_mb <= 0 {
        return Err("memory_mb must be > 0".to_string());
    }
    if req.max_runtime_sec <= 0 {
        return Err("max_runtime_sec must be > 0".to_string());
    }

    // Hard requirement: we must be able to drop to a dedicated agent user.
    // This requires running the sandbox runtime with sufficient privileges (typically root).
    let euid = unsafe { libc::geteuid() };
    if euid != 0 {
        return Err("sandbox runtime must run as root to setuid/setgid to the dedicated agent user".to_string());
    }

    let (uid, gid) = lookup_user_ids(&state.cfg.agent_user)
        .map_err(|e| format!("failed to resolve agent user {}: {}", state.cfg.agent_user, e))?;

    let pids_max = req.pids_max.unwrap_or(state.cfg.default_pids_max);
    let cleanup_workspace = req.cleanup_workspace.unwrap_or(false);
    let disable_network = req.disable_network.unwrap_or(true);

    let workspace_path = state
        .cfg
        .run_root
        .join(&req.agent_id)
        .join(&req.run_id);
    fs::create_dir_all(&workspace_path).map_err(|e| format!("create workspace: {}", e))?;
    chown_recursive(&workspace_path, uid, gid).map_err(|e| format!("chown workspace: {}", e))?;

    // Per-run rootfs for mount-namespace isolation: bind-mount minimal host paths read-only,
    // workspace read-write; agent process will chroot here so it cannot access host paths.
    let rootfs = workspace_path.join(".rootfs");
    create_rootfs_dirs(&rootfs).map_err(|e| format!("create rootfs dirs: {}", e))?;

    let sandbox_id = format!("sandbox-{}", req.run_id);

    let workspace_path_c = workspace_path.clone();
    let working_dir_opt = req.working_dir.clone();
    let mut cmd = Command::new(&req.command[0]);
    if req.command.len() > 1 {
        cmd.args(&req.command[1..]);
    }
    cmd.current_dir(&workspace_path);
    cmd.stdin(Stdio::null());
    cmd.stdout(Stdio::inherit());
    cmd.stderr(Stdio::inherit());

    if let Some(ref wd) = req.working_dir {
        cmd.current_dir(workspace_path.join(wd));
    }
    if let Some(env) = req.env.as_ref() {
        cmd.envs(env);
    }
    cmd.env("OPENCLAW_WORKSPACE", workspace_path.to_string_lossy().to_string());
    cmd.env("OPENCLAW_RUN_ID", req.run_id.clone());
    cmd.env("OPENCLAW_AGENT_ID", req.agent_id.clone());

    // Pre-exec: per-run mount namespace, restrict filesystem view, then drop privileges.
    unsafe {
        cmd.pre_exec(move || {
            // Per-run mount namespace so agent cannot see host filesystem.
            if libc::unshare(libc::CLONE_NEWNS) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            if setup_chroot_rootfs(&workspace_path_c, working_dir_opt.as_deref()).is_err() {
                return Err(std::io::Error::last_os_error());
            }

            // Optional: disable network by moving into a new network namespace with no setup.
            if disable_network {
                let rc = libc::unshare(libc::CLONE_NEWNET);
                if rc != 0 {
                    return Err(std::io::Error::last_os_error());
                }
            }

            // New process group so we can kill the whole tree.
            if libc::setpgid(0, 0) != 0 {
                return Err(std::io::Error::last_os_error());
            }

            // Clear supplementary groups.
            if libc::setgroups(0, std::ptr::null()) != 0 {
                return Err(std::io::Error::last_os_error());
            }

            // Drop privileges.
            if libc::setgid(gid) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            if libc::setuid(uid) != 0 {
                return Err(std::io::Error::last_os_error());
            }

            Ok(())
        });
    }

    let mut child: Child = cmd.spawn().map_err(|e| format!("spawn: {}", e))?;
    let pid = child.id() as i32;

    // Apply cgroup v2 constraints (best-effort). If these fail, we treat it as an error
    // because the phase explicitly requires resource limits.
    let cgroup_path = apply_cgroup_constraints(&req.run_id, pid, req.cpu_cores, req.memory_mb, pids_max)
        .map_err(|e| format!("cgroup apply failed: {}", e))?;

    let started_at = now_unix_ms();

    let record = RunRecord {
        run_id: req.run_id.clone(),
        sandbox_id: sandbox_id.clone(),
        pid,
        started_at_unix_ms: started_at,
        stopped_at_unix_ms: None,
        exit_code: None,
        state: RunState::Running,
        workspace_path: workspace_path.to_string_lossy().to_string(),
        cgroup_path: cgroup_path.clone(),
        failure_reason: None,
        cleanup_workspace,
    };

    {
        let mut runs = state.runs.lock().unwrap();
        runs.insert(req.run_id.clone(), record);
    }

    // Waiter thread: update state on process exit and cleanup cgroup/workspace.
    let st = state.clone();
    let run_id = req.run_id.clone();
    thread::spawn(move || {
        let exit_code = match child.wait() {
            Ok(status) => status.code().unwrap_or(-1),
            Err(_) => -1,
        };
        finalize_run(&st, &run_id, exit_code, None);
    });

    // Timeout thread: kill process group if still running after max_runtime_sec.
    let st2 = state.clone();
    let run_id2 = req.run_id.clone();
    let timeout = req.max_runtime_sec as u64;
    thread::spawn(move || {
        thread::sleep(Duration::from_secs(timeout));
        let should_kill = {
            let runs = st2.runs.lock().unwrap();
            runs.get(&run_id2).map(|r| r.state == RunState::Running).unwrap_or(false)
        };
        if should_kill {
            let _ = kill_run_process_group(&st2, &run_id2, libc::SIGKILL);
            let reason = Some("timed_out".to_string());
            finalize_run(&st2, &run_id2, -1, reason);
        }
    });

    Ok(StartRunResponse {
        sandbox_id,
        pid,
        workspace_path: workspace_path.to_string_lossy().to_string(),
        cgroup_path,
    })
}

fn handle_stop_run(state: &ServerState, req: StopRunRequest) -> Result<StopRunResponse, String> {
    {
        let mut runs = state.runs.lock().unwrap();
        if let Some(r) = runs.get_mut(&req.run_id) {
            if r.state == RunState::Running {
                r.state = RunState::Stopped;
                r.failure_reason = Some("stopped_by_request".to_string());
                r.stopped_at_unix_ms = Some(now_unix_ms());
            }
        } else {
            return Err("run not found".to_string());
        }
    }

    // Graceful-ish: SIGTERM then SIGKILL after a short delay.
    kill_run_process_group(state, &req.run_id, libc::SIGTERM)?;
    thread::sleep(Duration::from_millis(500));
    let _ = kill_run_process_group(state, &req.run_id, libc::SIGKILL);
    Ok(StopRunResponse { stopped: true })
}

fn handle_cleanup_workspace(
    state: &ServerState,
    req: CleanupWorkspaceRequest,
) -> Result<CleanupWorkspaceResponse, String> {
    let workspace_path = state.cfg.run_root.join(&req.agent_id).join(&req.run_id);
    if !workspace_path.starts_with(&state.cfg.run_root) {
        return Err("path not under run_root".to_string());
    }
    if workspace_path.exists() {
        fs::remove_dir_all(&workspace_path).map_err(|e| format!("remove workspace: {}", e))?;
        Ok(CleanupWorkspaceResponse { cleaned: true })
    } else {
        Ok(CleanupWorkspaceResponse { cleaned: false })
    }
}

fn handle_get_status(state: &ServerState, req: GetRunStatusRequest) -> Result<GetRunStatusResponse, String> {
    let runs = state.runs.lock().unwrap();
    let r = runs.get(&req.run_id).ok_or("run not found")?;

    Ok(GetRunStatusResponse {
        run_id: r.run_id.clone(),
        sandbox_id: r.sandbox_id.clone(),
        state: r.state.as_str().to_string(),
        pid: Some(r.pid),
        exit_code: r.exit_code,
        started_at_unix_ms: Some(r.started_at_unix_ms),
        stopped_at_unix_ms: r.stopped_at_unix_ms,
        workspace_path: Some(r.workspace_path.clone()),
        failure_reason: r.failure_reason.clone(),
    })
}

/// Resolve path from params; must be under workspace (no escape). Normalizes ".." and ".".
fn tool_path_under_workspace(workspace_path: &Path, params: &serde_json::Value) -> Result<PathBuf, String> {
    let path_str = params
        .get("path")
        .and_then(|v| v.as_str())
        .ok_or("params.path (string) required")?;
    let trimmed = path_str.trim_start_matches('/');
    let mut parts = Vec::new();
    for p in trimmed.split('/') {
        match p {
            "" | "." => {}
            ".." => {
                parts.pop().ok_or("path must not escape workspace")?;
            }
            _ => parts.push(p),
        }
    }
    let full = workspace_path.join(parts.join("/"));
    let ws_canon = workspace_path.canonicalize().map_err(|e| format!("workspace: {}", e))?;
    let full_canon = full.canonicalize().unwrap_or_else(|_| full.clone());
    if !full_canon.starts_with(&ws_canon) {
        return Err("path must be under workspace".to_string());
    }
    Ok(full_canon)
}

fn handle_execute_tool(state: &ServerState, req: ExecuteToolRequest) -> Result<serde_json::Value, String> {
    let workspace_path = {
        let runs = state.runs.lock().unwrap();
        let r = runs.get(&req.run_id).ok_or("run not found")?;
        PathBuf::from(&r.workspace_path)
    };

    let (uid, gid) = lookup_user_ids(&state.cfg.agent_user)
        .map_err(|e| format!("agent user: {}", e))?;

    let params = &req.params;
    let result = match req.tool.as_str() {
        "filesystem.read_file" => {
            let path = tool_path_under_workspace(&workspace_path, params)?;
            let content = fs::read_to_string(&path).map_err(|e| format!("read_file: {}", e))?;
            serde_json::json!({ "content": content })
        }
        "filesystem.write_file" => {
            let path = tool_path_under_workspace(&workspace_path, params)?;
            let content = params
                .get("content")
                .and_then(|v| v.as_str())
                .ok_or("params.content (string) required")?;
            if let Some(parent) = path.parent() {
                let _ = fs::create_dir_all(parent);
            }
            fs::write(&path, content).map_err(|e| format!("write_file: {}", e))?;
            serde_json::json!({ "ok": true })
        }
        "filesystem.delete_file" => {
            let path = tool_path_under_workspace(&workspace_path, params)?;
            if path.is_dir() {
                fs::remove_dir(&path).map_err(|e| format!("delete_file (dir): {}", e))?;
            } else {
                fs::remove_file(&path).map_err(|e| format!("delete_file: {}", e))?;
            }
            serde_json::json!({ "ok": true })
        }
        "process.exec" | "shell.exec" => {
            let (argv, working_dir): (Vec<String>, Option<String>) = if req.tool == "shell.exec" {
                let cmd = params
                    .get("command")
                    .and_then(|v| v.as_str())
                    .ok_or("params.command required for shell.exec")?;
                (vec!["/bin/sh".to_string(), "-c".to_string(), cmd.to_string()], None)
            } else {
                let arr = params
                    .get("argv")
                    .and_then(|v| v.as_array())
                    .ok_or("params.argv (array of strings) required for process.exec")?;
                let argv: Vec<String> = arr
                    .iter()
                    .filter_map(|v| v.as_str().map(String::from))
                    .collect();
                if argv.is_empty() {
                    return Err("argv must be non-empty".to_string());
                }
                (argv, None)
            };
            let (stdout, stderr, exit_code) = exec_in_run_env(&workspace_path, uid, gid, &argv, working_dir.as_deref())?;
            serde_json::json!({
                "stdout": stdout,
                "stderr": stderr,
                "exit_code": exit_code
            })
        }
        _ => return Err(format!("unknown tool: {}", req.tool)),
    };
    Ok(result)
}

/// Runs a command in the same chroot/workspace environment as the run (for process.exec / shell.exec).
fn exec_in_run_env(
    workspace_path: &Path,
    uid: u32,
    gid: u32,
    argv: &[String],
    working_dir: Option<&str>,
) -> Result<(String, String, i32), String> {
    use std::process::Output;
    let rootfs = workspace_path.join(".rootfs");
    if !rootfs.exists() {
        return Err("run rootfs not found (run may not have started with fs isolation)".to_string());
    }
    let mut cmd = std::process::Command::new(&argv[0]);
    cmd.args(&argv[1..]);
    cmd.stdin(std::process::Stdio::null());
    cmd.stdout(std::process::Stdio::piped());
    cmd.stderr(std::process::Stdio::piped());
    cmd.current_dir(workspace_path);

    let workspace_path = workspace_path.to_path_buf();
    let wd = working_dir.map(String::from);
    unsafe {
        cmd.pre_exec(move || {
            if libc::unshare(libc::CLONE_NEWNS) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            if setup_chroot_rootfs(&workspace_path, wd.as_deref()).is_err() {
                return Err(std::io::Error::new(std::io::ErrorKind::Other, "chroot setup"));
            }
            if libc::setgid(gid) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            if libc::setuid(uid) != 0 {
                return Err(std::io::Error::last_os_error());
            }
            Ok(())
        });
    }

    let output: Output = cmd.output().map_err(|e| format!("exec: {}", e))?;
    let stdout = String::from_utf8_lossy(&output.stdout).to_string();
    let stderr = String::from_utf8_lossy(&output.stderr).to_string();
    let exit_code = output.status.code().unwrap_or(-1);
    Ok((stdout, stderr, exit_code))
}

fn finalize_run(state: &ServerState, run_id: &str, exit_code: i32, reason: Option<String>) {
    let mut maybe_cleanup = None;
    let mut workspace = None;
    let mut cgroup_path = None;

    {
        let mut runs = state.runs.lock().unwrap();
        if let Some(r) = runs.get_mut(run_id) {
            r.exit_code = Some(exit_code);
            if r.stopped_at_unix_ms.is_none() {
                r.stopped_at_unix_ms = Some(now_unix_ms());
            }

            // If the run was already explicitly marked as stopped or timed out, don't override.
            if r.state == RunState::Stopped || r.state == RunState::TimedOut {
                // Keep existing state and failure_reason.
            } else if reason.as_deref() == Some("timed_out") {
                r.state = RunState::TimedOut;
                r.failure_reason = Some("timed_out".to_string());
            } else if exit_code == 0 {
                r.state = RunState::Exited;
            } else {
                r.state = RunState::Failed;
                r.failure_reason = Some(format!("exit_code:{}", exit_code));
            }
            maybe_cleanup = Some(r.cleanup_workspace);
            workspace = Some(r.workspace_path.clone());
            cgroup_path = r.cgroup_path.clone();
        }
    }

    if let Some(path) = cgroup_path.as_deref() {
        let _ = cleanup_cgroup(path);
    }
    // Remove per-run rootfs dir (mount points existed only in child's namespace; here they're empty).
    if let Some(ws) = workspace.as_deref() {
        let _ = fs::remove_dir_all(Path::new(ws).join(".rootfs"));
    }
    if maybe_cleanup.unwrap_or(false) {
        if let Some(ws) = workspace.as_deref() {
            let _ = fs::remove_dir_all(ws);
        }
    }
}

fn kill_run_process_group(state: &ServerState, run_id: &str, sig: i32) -> Result<(), String> {
    let pid = {
        let runs = state.runs.lock().unwrap();
        runs.get(run_id).map(|r| r.pid).ok_or("run not found")?
    };
    // Negative pid targets the process group (we setpgid to pid).
    let rc = unsafe { libc::kill(-pid, sig) };
    if rc != 0 {
        return Err(format!("kill failed: {}", std::io::Error::last_os_error()));
    }
    Ok(())
}

fn apply_cgroup_constraints(
    run_id: &str,
    pid: i32,
    cpu_cores: f64,
    memory_mb: i64,
    pids_max: i64,
) -> Result<Option<String>, String> {
    // cgroups v2 expected.
    let cgroup_root = Path::new("/sys/fs/cgroup");
    if !cgroup_root.exists() {
        return Err("/sys/fs/cgroup not found".to_string());
    }

    let base = cgroup_root.join("openclaw").join(run_id);
    fs::create_dir_all(&base).map_err(|e| format!("create cgroup dir: {}", e))?;

    // CPU: quota/period.
    let period_us: u64 = 100_000;
    let quota_us: u64 = (cpu_cores * period_us as f64) as u64;
    fs::write(base.join("cpu.max"), format!("{} {}\n", quota_us, period_us))
        .map_err(|e| format!("write cpu.max: {}", e))?;

    // Memory in bytes.
    let mem_bytes: i64 = memory_mb * 1024 * 1024;
    fs::write(base.join("memory.max"), format!("{}\n", mem_bytes))
        .map_err(|e| format!("write memory.max: {}", e))?;

    // PIDs.
    fs::write(base.join("pids.max"), format!("{}\n", pids_max))
        .map_err(|e| format!("write pids.max: {}", e))?;

    // Attach process.
    fs::write(base.join("cgroup.procs"), format!("{}\n", pid))
        .map_err(|e| format!("write cgroup.procs: {}", e))?;

    Ok(Some(base.to_string_lossy().to_string()))
}

fn cleanup_cgroup(path: &str) -> Result<(), String> {
    fs::remove_dir_all(path).map_err(|e| format!("remove cgroup: {}", e))?;
    Ok(())
}

fn lookup_user_ids(username: &str) -> Result<(u32, u32), String> {
    use std::ffi::CString;
    unsafe {
        let c_username = CString::new(username).map_err(|_| "invalid username")?;
        let mut pwd: libc::passwd = std::mem::zeroed();
        let mut result: *mut libc::passwd = std::ptr::null_mut();
        let mut buf = vec![0u8; 16 * 1024];
        let rc = libc::getpwnam_r(
            c_username.as_ptr(),
            &mut pwd,
            buf.as_mut_ptr() as *mut libc::c_char,
            buf.len(),
            &mut result,
        );
        if rc != 0 || result.is_null() {
            return Err("user not found".to_string());
        }
        Ok((pwd.pw_uid, pwd.pw_gid))
    }
}

fn chown_recursive(path: &Path, uid: u32, gid: u32) -> Result<(), String> {
    // Best-effort: only chown root dir now; recursive ownership can be expensive.
    // For MVP, we chown the workspace root and rely on created files inheriting.
    let c_path = std::ffi::CString::new(path.as_os_str().as_bytes())
        .map_err(|_| "invalid path")?;
    let rc = unsafe { libc::chown(c_path.as_ptr(), uid, gid) };
    if rc != 0 {
        return Err(std::io::Error::last_os_error().to_string());
    }
    Ok(())
}

fn now_unix_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_else(|_| Duration::from_secs(0))
        .as_millis() as u64
}

fn env_or(key: &str, def: &str) -> String {
    std::env::var(key).unwrap_or_else(|_| def.to_string())
}

