package runs

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/openclaw/control-plane/internal/agents"
	"github.com/openclaw/control-plane/internal/events"
	"github.com/openclaw/control-plane/internal/policy"
	"github.com/openclaw/control-plane/internal/sandbox"
	"github.com/openclaw/control-plane/internal/store"
	"github.com/openclaw/control-plane/internal/tools"
)

// Store holds runs in memory and persists them to SQLite.
type Store struct {
	mu   sync.Mutex
	runs map[string]Run
	db   *sql.DB

	events *events.Store
	logger *log.Logger
}

// NewStore loads runs from DB into memory and persists writes to DB.
func NewStore(db *sql.DB, eventStore *events.Store, logger *log.Logger) (*Store, error) {
	s := &Store{
		runs:   make(map[string]Run),
		db:     db,
		events: eventStore,
		logger: logger,
	}
	if db != nil {
		list, err := store.ListRuns(context.Background(), db)
		if err != nil {
			return nil, err
		}
		for _, r := range list {
			s.runs[r.ID] = r
		}
	}
	return s, nil
}

// put saves a run to memory and to DB.
func (s *Store) put(ctx context.Context, r Run) {
	s.mu.Lock()
	s.runs[r.ID] = r
	s.mu.Unlock()
	if s.db != nil {
		_ = store.SaveRun(ctx, s.db, r)
	}
}

// Service orchestrates runs using registry, policy store, sandbox, and events.
type Service struct {
	store         *Store
	agentRegistry *agents.Registry
	policyStore   *policy.Store
	sandboxClient sandbox.Client
	toolRegistry  *tools.Registry
	events        *events.Store
	logger        *log.Logger
}

func NewService(
	store *Store,
	agentRegistry *agents.Registry,
	policyStore *policy.Store,
	sandboxClient sandbox.Client,
	toolRegistry *tools.Registry,
	eventStore *events.Store,
	logger *log.Logger,
) *Service {
	return &Service{
		store:         store,
		agentRegistry: agentRegistry,
		policyStore:   policyStore,
		sandboxClient: sandboxClient,
		toolRegistry:  toolRegistry,
		events:        eventStore,
		logger:        logger,
	}
}

// CreateRun creates a new run record and, if policy permits, starts a process in the sandbox.
func (s *Service) CreateRun(ctx context.Context, agentID string) (Run, error) {
	agent, ok := s.agentRegistry.Get(agentID)
	if !ok {
		return Run{}, ErrAgentNotFound
	}

	// Ensure a policy exists for this agent.
	if _, ok := s.policyStore.Get(agentID); !ok {
		return Run{}, ErrPolicyNotFound
	}

	now := time.Now().UTC()
	run := Run{
		ID:        uuid.NewString(),
		AgentID:   agent.ID,
		State:     StateStarting,
		CreatedAt: now,
		UpdatedAt: now,
	}

	s.store.put(ctx, run)

	// Enforce tool allowlist for shell.exec (deny-by-default).
	if !s.policyStore.ToolAllowed(agent.ID, "shell.exec") {
		reason := "policy.denied: tool shell.exec not allowed"
		nowDenied := time.Now().UTC()
		run.State = StateDenied
		run.UpdatedAt = nowDenied
		run.FailureReason = &reason
		s.store.put(ctx, run)

		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: nowDenied,
			Type:      events.TypePolicyDenied,
			Severity:  events.SeverityError,
			Summary:   "run denied by policy (tool shell.exec)",
			Payload: map[string]interface{}{
				"run_id":   run.ID,
				"agent_id": run.AgentID,
				"tool":     "shell.exec",
			},
			Source: "runs.service",
		})
		return Run{}, ErrPolicyDenied
	}

	// Enforce filesystem policy for workspace path if present.
	wsPath := agent.Manifest.Workspace.Path
	if wsPath != "" {
		readOK := s.policyStore.FilesystemAllowed(agent.ID, "read", wsPath)
		writeOK := s.policyStore.FilesystemAllowed(agent.ID, "write", wsPath)
		if !readOK || !writeOK {
			reason := "policy.denied: workspace path not allowed for filesystem read/write"
			nowDenied := time.Now().UTC()
			run.State = StateDenied
			run.UpdatedAt = nowDenied
			run.FailureReason = &reason
			s.store.put(ctx, run)

			_ = s.events.Append(ctx, events.Event{
				ID:        uuid.NewString(),
				Timestamp: nowDenied,
				Type:      events.TypePolicyDenied,
				Severity:  events.SeverityError,
				Summary:   "run denied by policy (filesystem)",
				Payload: map[string]interface{}{
					"run_id":        run.ID,
					"agent_id":      run.AgentID,
					"workspacePath": wsPath,
					"read_allowed":  readOK,
					"write_allowed": writeOK,
				},
				Source: "runs.service",
			})
			return Run{}, ErrPolicyDenied
		}
	}

	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: now,
		Type:      events.TypeRunCreated,
		Severity:  events.SeverityInfo,
		Summary:   "run created",
		Payload: map[string]interface{}{
			"run_id":   run.ID,
			"agent_id": run.AgentID,
		},
		Source: "runs.service",
	})

	// Request sandbox to start a real process.
	startReq := sandbox.StartRunRequest{
		RunID:           run.ID,
		AgentID:         run.AgentID,
		Command:         agent.Manifest.Entrypoint.Command,
		WorkingDir:      agent.Manifest.Entrypoint.WorkingDir,
		Env:             agent.Manifest.Entrypoint.Env,
		CPUCores:        agent.Manifest.Resources.CPUCores,
		MemoryMB:        agent.Manifest.Resources.MemoryMB,
		MaxRuntimeSec:   agent.Manifest.Resources.MaxRuntimeSec,
		PidsMax:         64,
		CleanupWorkspace: false,
		DisableNetwork:  true, // locked MVP decision: no outbound network
	}

	startResp, err := s.sandboxClient.StartRun(ctx, startReq)
	if err != nil {
		// Mark run as failed.
		reason := err.Error()
		now2 := time.Now().UTC()
		run.State = StateFailed
		run.UpdatedAt = now2
		run.FailureReason = &reason
		s.store.put(ctx, run)

		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: now2,
			Type:      events.TypeRunFailed,
			Severity:  events.SeverityError,
			Summary:   "run failed to start in sandbox",
			Payload: map[string]interface{}{
				"run_id":   run.ID,
				"agent_id": run.AgentID,
				"error":    reason,
			},
			Source: "runs.service",
		})
		return run, nil
	}

	now3 := time.Now().UTC()
	run.State = StateRunning
	run.UpdatedAt = now3
	run.StartedAt = &now3
	run.SandboxID = &startResp.SandboxID
	pid := startResp.PID
	run.PID = &pid
	run.WorkspacePath = &startResp.WorkspacePath
	run.CgroupPath = startResp.CgroupPath

	s.store.put(ctx, run)

	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: now3,
		Type:      events.TypeRunStarted,
		Severity:  events.SeverityInfo,
		Summary:   "run started (process launched in sandbox)",
		Payload: map[string]interface{}{
			"run_id":          run.ID,
			"agent_id":        run.AgentID,
			"sandbox_id":      startResp.SandboxID,
			"pid":             startResp.PID,
			"workspace_path":  startResp.WorkspacePath,
			"cgroup_path":     startResp.CgroupPath,
		},
		Source: "runs.service",
	})

	// Monitor status asynchronously and update run state + emit events.
	go s.monitorRun(run.ID)

	return run, nil
}

// ReconcileStaleRuns marks runs that were running/starting before a restart but are
// no longer alive in the sandbox as failed. Call on startup.
func (s *Service) ReconcileStaleRuns(ctx context.Context) {
	s.store.mu.Lock()
	var toReconcile []Run
	for _, r := range s.store.runs {
		if r.State == StateRunning || r.State == StateStarting {
			toReconcile = append(toReconcile, r)
		}
	}
	s.store.mu.Unlock()

	for _, r := range toReconcile {
		status, err := s.sandboxClient.GetRunStatus(ctx, r.ID)
		if err != nil {
			// Sandbox doesn't know this run (e.g. sandbox restarted).
			r.State = StateFailed
			reason := "stale_after_restart: " + err.Error()
			r.FailureReason = &reason
			now := time.Now().UTC()
			r.UpdatedAt = now
			r.StoppedAt = &now
			s.store.put(ctx, r)
			if s.logger != nil {
				s.logger.Printf("reconciled stale run %s: %s", r.ID, reason)
			}
			_ = s.events.Append(ctx, events.Event{
				ID:        uuid.NewString(),
				Timestamp: now,
				Type:      events.TypeRunFailed,
				Severity:  events.SeverityWarn,
				Summary:   "run marked stale after restart",
				Payload: map[string]interface{}{"run_id": r.ID, "agent_id": r.AgentID, "reason": reason},
				Source:    "runs.reconcile",
			})
			continue
		}
		if status.State != "running" {
			// Sandbox says it's done; update our state.
			r.UpdatedAt = time.Now().UTC()
			r.StoppedAt = &r.UpdatedAt
			if status.ExitCode != nil {
				r.ExitCode = status.ExitCode
			}
			if status.FailureReason != nil {
				r.FailureReason = status.FailureReason
			}
			switch status.State {
			case "exited":
				r.State = StateSucceeded
			case "failed", "timed_out":
				r.State = StateFailed
			case "stopped":
				r.State = StateStopped
			default:
				r.State = StateFailed
				reason := "unknown: " + status.State
				r.FailureReason = &reason
			}
			s.store.put(ctx, r)
		}
	}
}

// CleanupStaleWorkspaces removes workspace dirs for terminal runs older than maxAge.
// Call via API or on a schedule.
func (s *Service) CleanupStaleWorkspaces(ctx context.Context, maxAge time.Duration) (cleaned int, err error) {
	cutoff := time.Now().UTC().Add(-maxAge)
	terminal := []State{StateSucceeded, StateFailed, StateStopped, StateTimedOut}

	s.store.mu.Lock()
	var toClean []Run
	for _, r := range s.store.runs {
		for _, t := range terminal {
			if r.State == t && r.StoppedAt != nil && r.StoppedAt.Before(cutoff) {
				toClean = append(toClean, r)
				break
			}
		}
	}
	s.store.mu.Unlock()

	for _, r := range toClean {
		if err := s.sandboxClient.CleanupWorkspace(ctx, r.AgentID, r.ID); err != nil {
			if s.logger != nil {
				s.logger.Printf("cleanup workspace %s/%s: %v", r.AgentID, r.ID, err)
			}
			continue
		}
		cleaned++
	}
	return cleaned, nil
}

// List returns all known runs.
func (s *Service) List() []Run {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	out := make([]Run, 0, len(s.store.runs))
	for _, r := range s.store.runs {
		out = append(out, r)
	}
	return out
}

// Get returns a run by ID if present.
func (s *Service) Get(id string) (Run, bool) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	r, ok := s.store.runs[id]
	return r, ok
}

// StopRun requests the sandbox runtime to terminate the run's process.
func (s *Service) StopRun(ctx context.Context, id string) (Run, error) {
	s.store.mu.Lock()
	run, ok := s.store.runs[id]
	s.store.mu.Unlock()
	if !ok {
		return Run{}, ErrRunNotFound
	}

	// Request stop in sandbox runtime.
	if err := s.sandboxClient.StopRun(ctx, id); err != nil {
		return Run{}, err
	}

	now := time.Now().UTC()
	run.State = StateStopped
	run.UpdatedAt = now
	run.StoppedAt = &now
	s.store.put(ctx, run)

	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: now,
		Type:      events.TypeRunStopped,
		Severity:  events.SeverityInfo,
		Summary:   "run stop requested",
		Payload: map[string]interface{}{
			"run_id":   run.ID,
			"agent_id": run.AgentID,
		},
		Source: "runs.service",
	})

	return run, nil
}

// InvokeTool runs a controlled tool for a run: checks tool exists, policy allows it, logs, then executes.
// Every invocation is logged (allowed or denied). Returns result or ErrToolDenied / ErrToolNotFound / ErrRunNotFound.
func (s *Service) InvokeTool(ctx context.Context, runID, toolName string, params map[string]interface{}) (map[string]interface{}, error) {
	run, ok := s.Get(runID)
	if !ok {
		return nil, ErrRunNotFound
	}
	agentID := run.AgentID

	if !s.toolRegistry.Exists(toolName) {
		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypeToolDenied,
			Severity:  events.SeverityError,
			Summary:   "tool not found in registry",
			Payload: map[string]interface{}{
				"run_id": runID, "agent_id": agentID, "tool": toolName,
				"error": "tool \"" + toolName + "\" is not registered",
			},
			Source: "runs.tools",
		})
		return nil, ErrToolNotFound
	}

	if !s.policyStore.ToolAllowed(agentID, toolName) {
		msg := "policy denies tool \"" + toolName + "\" for this agent (add it to tools.allowed in policy)"
		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypeToolDenied,
			Severity:  events.SeverityError,
			Summary:   msg,
			Payload: map[string]interface{}{
				"run_id": runID, "agent_id": agentID, "tool": toolName, "error": msg,
			},
			Source: "runs.tools",
		})
		return nil, ErrToolDenied
	}

	result, err := s.sandboxClient.ExecuteTool(ctx, runID, agentID, toolName, params)
	if err != nil {
		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypeToolInvoked,
			Severity:  events.SeverityWarn,
			Summary:   "tool execution failed",
			Payload: map[string]interface{}{
				"run_id": runID, "agent_id": agentID, "tool": toolName, "error": err.Error(),
			},
			Source: "runs.tools",
		})
		return nil, err
	}

	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: time.Now().UTC(),
		Type:      events.TypeToolInvoked,
		Severity:  events.SeverityInfo,
		Summary:   "tool invoked",
		Payload: map[string]interface{}{
			"run_id": runID, "agent_id": agentID, "tool": toolName, "result": result,
		},
		Source: "runs.tools",
	})
	return result, nil
}

func (s *Service) monitorRun(runID string) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		status, err := s.sandboxClient.GetRunStatus(ctx, runID)
		cancel()
		if err != nil {
			// If sandbox runtime can't find it, stop monitoring.
			return
		}

		// Terminal states from sandbox: exited/failed/timed_out/stopped
		if status.State != "running" {
			s.store.mu.Lock()
			run, ok := s.store.runs[runID]
			if !ok {
				s.store.mu.Unlock()
				return
			}
			s.store.mu.Unlock()
			now := time.Now().UTC()
			run.UpdatedAt = now
			run.StoppedAt = &now
			if status.ExitCode != nil {
				run.ExitCode = status.ExitCode
			}
			if status.FailureReason != nil {
				run.FailureReason = status.FailureReason
			}
			switch status.State {
			case "exited":
				run.State = StateSucceeded
			case "failed":
				run.State = StateFailed
			case "timed_out":
				run.State = StateTimedOut
			case "stopped":
				run.State = StateStopped
			default:
				run.State = StateFailed
				reason := "unknown sandbox state: " + status.State
				run.FailureReason = &reason
			}
			s.store.put(context.Background(), run)

			_ = s.events.Append(context.Background(), events.Event{
				ID:        uuid.NewString(),
				Timestamp: now,
				Type:      events.TypeRunStateChanged,
				Severity:  events.SeverityInfo,
				Summary:   "run reached terminal state",
				Payload: map[string]interface{}{
					"run_id":   run.ID,
					"agent_id": run.AgentID,
					"state":    string(run.State),
					"exit_code": run.ExitCode,
					"failure_reason": run.FailureReason,
				},
				Source: "runs.monitor",
			})

			return
		}
	}
}

var (
	// ErrAgentNotFound indicates an unknown agent ID.
	ErrAgentNotFound = sandboxError("agent not found")
	// ErrPolicyNotFound indicates no policy associated with the agent.
	ErrPolicyNotFound = sandboxError("policy not found for agent")
	// ErrPolicyDenied indicates the policy explicitly denied the requested action.
	ErrPolicyDenied = sandboxError("policy denied action")
	// ErrRunNotFound indicates run lookup failure.
	ErrRunNotFound = sandboxError("run not found")
	// ErrToolNotFound indicates the tool name is not in the registry.
	ErrToolNotFound = sandboxError("tool not found in registry")
	// ErrToolDenied indicates the agent's policy does not allow this tool.
	ErrToolDenied = sandboxError("policy denies this tool for the agent")
)

type sandboxError string

func (e sandboxError) Error() string { return string(e) }

