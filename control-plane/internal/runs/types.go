package runs

import (
	"time"
)

// State represents the lifecycle state of a run.
type State string

const (
	StatePending   State = "pending"
	StateStarting  State = "starting"
	StateRunning   State = "running"
	StateStopping  State = "stopping"
	StateStopped   State = "stopped"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateTimedOut  State = "timed_out"
	StateDenied    State = "denied"
)

// Run represents an agent run tracked by the control plane.
type Run struct {
	ID            string     `json:"id"`
	AgentID        string     `json:"agent_id"`
	State          State      `json:"state"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	StoppedAt      *time.Time `json:"stopped_at,omitempty"`
	FailureReason  *string    `json:"failure_reason,omitempty"`

	// Sandbox metadata (populated once the sandbox runtime starts a process).
	SandboxID      *string `json:"sandbox_id,omitempty"`
	PID            *int    `json:"pid,omitempty"`
	WorkspacePath  *string `json:"workspace_path,omitempty"`
	CgroupPath     *string `json:"cgroup_path,omitempty"`
	ExitCode       *int    `json:"exit_code,omitempty"`
}

