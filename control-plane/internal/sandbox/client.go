package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/openclaw/control-plane/internal/events"
)

// Client defines the interface to the sandbox runtime.
type Client interface {
	StartRun(ctx context.Context, req StartRunRequest) (StartRunResponse, error)
	StopRun(ctx context.Context, runID string) error
	GetRunStatus(ctx context.Context, runID string) (StatusResponse, error)
	CleanupWorkspace(ctx context.Context, agentID, runID string) error
	// ExecuteTool runs a controlled tool in the run's workspace; params and result are tool-specific.
	ExecuteTool(ctx context.Context, runID, agentID, toolName string, params map[string]interface{}) (map[string]interface{}, error)
}

// StartRunRequest describes the sandbox and process to be started.
type StartRunRequest struct {
	RunID          string
	AgentID        string
	Command        []string
	WorkingDir     string
	Env            map[string]string
	CPUCores       float64
	MemoryMB       int
	MaxRuntimeSec  int
	PidsMax        int
	CleanupWorkspace bool
	DisableNetwork bool
}

// StartRunResponse contains basic metadata about the started run.
type StartRunResponse struct {
	SandboxID     string  `json:"sandbox_id"`
	PID           int     `json:"pid"`
	WorkspacePath string  `json:"workspace_path"`
	CgroupPath    *string `json:"cgroup_path"`
}

// StatusResponse represents minimal status info for a run.
type StatusResponse struct {
	RunID          string  `json:"run_id"`
	SandboxID      string  `json:"sandbox_id"`
	State          string  `json:"state"`
	PID            *int    `json:"pid"`
	ExitCode       *int    `json:"exit_code"`
	StartedAtUnixMS *uint64 `json:"started_at_unix_ms"`
	StoppedAtUnixMS *uint64 `json:"stopped_at_unix_ms"`
	WorkspacePath  *string `json:"workspace_path"`
	FailureReason  *string `json:"failure_reason"`
}

// stubClient is a non-functional implementation used until the Rust sandbox is integrated.
type stubClient struct {
	events *events.Store
	logger *log.Logger
}

// NewStubClient creates a stub sandbox client that only logs requests.
func NewStubClient(eventStore *events.Store, logger *log.Logger) Client {
	return &stubClient{
		events: eventStore,
		logger: logger,
	}
}

func (s *stubClient) StartRun(ctx context.Context, req StartRunRequest) (StartRunResponse, error) {
	// No real process is started in this phase.
	s.logger.Printf("sandbox stub: StartRun called for run %s (agent %s); no process launched", req.RunID, req.AgentID)
	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: time.Now().UTC(),
		Type:      events.TypeSandboxRequested,
		Severity:  events.SeverityDebug,
		Summary:   "sandbox start requested (stub; no process execution)",
		Payload: map[string]interface{}{
			"run_id":   req.RunID,
			"agent_id": req.AgentID,
		},
		Source: "sandbox.stubClient",
	})
	return StartRunResponse{
		SandboxID:     "stub-" + req.RunID,
		PID:           0,
		WorkspacePath: "",
		CgroupPath:    nil,
	}, nil
}

func (s *stubClient) StopRun(ctx context.Context, runID string) error {
	s.logger.Printf("sandbox stub: StopRun called for run %s; no process stop implemented", runID)
	return nil
}

func (s *stubClient) GetRunStatus(ctx context.Context, runID string) (StatusResponse, error) {
	s.logger.Printf("sandbox stub: GetRunStatus called for run %s; returning unknown state", runID)
	return StatusResponse{
		RunID:     runID,
		SandboxID: "stub-" + runID,
		State:     "unknown",
	}, nil
}

func (s *stubClient) CleanupWorkspace(ctx context.Context, agentID, runID string) error {
	s.logger.Printf("sandbox stub: CleanupWorkspace called for %s/%s; no-op", agentID, runID)
	return nil
}

func (s *stubClient) ExecuteTool(ctx context.Context, runID, agentID, toolName string, params map[string]interface{}) (map[string]interface{}, error) {
	s.logger.Printf("sandbox stub: ExecuteTool %s for run %s; no-op", toolName, runID)
	// Stub returns a safe placeholder so callers see "success" and can test policy/logging.
	return map[string]interface{}{"stub": true, "tool": toolName}, nil
}

// unixClient implements IPC to the Rust sandbox runtime over a Unix domain socket
// using newline-delimited JSON RPC messages.
//
// This is local IPC only. It is not exposed over the network.
type unixClient struct {
	socketPath string
	logger     *log.Logger

	mu sync.Mutex
}

func NewUnixClient(socketPath string, logger *log.Logger) Client {
	if socketPath == "" {
		socketPath = os.Getenv("OPENCLAW_SANDBOX_SOCKET")
	}
	if socketPath == "" {
		socketPath = "/tmp/openclaw-sandbox.sock"
	}
	return &unixClient{socketPath: socketPath, logger: logger}
}

type rpcRequest struct {
	ID     string      `json:"id"`
	Method string      `json:"method"`
	Params interface{} `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *unixClient) StartRun(ctx context.Context, req StartRunRequest) (StartRunResponse, error) {
	params := map[string]interface{}{
		"run_id":            req.RunID,
		"agent_id":          req.AgentID,
		"command":           req.Command,
		"working_dir":       nilIfEmpty(req.WorkingDir),
		"env":               nilIfEmptyMap(req.Env),
		"cpu_cores":         req.CPUCores,
		"memory_mb":         req.MemoryMB,
		"max_runtime_sec":   req.MaxRuntimeSec,
		"pids_max":          nilIfZero(req.PidsMax),
		"cleanup_workspace": req.CleanupWorkspace,
		"disable_network":   req.DisableNetwork,
	}

	var resp StartRunResponse
	if err := c.call(ctx, "StartRun", params, &resp); err != nil {
		return StartRunResponse{}, err
	}
	return resp, nil
}

func (c *unixClient) StopRun(ctx context.Context, runID string) error {
	params := map[string]interface{}{"run_id": runID}
	var resp struct {
		Stopped bool `json:"stopped"`
	}
	return c.call(ctx, "StopRun", params, &resp)
}

func (c *unixClient) GetRunStatus(ctx context.Context, runID string) (StatusResponse, error) {
	params := map[string]interface{}{"run_id": runID}
	var resp StatusResponse
	if err := c.call(ctx, "GetRunStatus", params, &resp); err != nil {
		return StatusResponse{}, err
	}
	return resp, nil
}

func (c *unixClient) CleanupWorkspace(ctx context.Context, agentID, runID string) error {
	params := map[string]interface{}{"agent_id": agentID, "run_id": runID}
	var resp struct {
		Cleaned bool `json:"cleaned"`
	}
	return c.call(ctx, "CleanupWorkspace", params, &resp)
}

func (c *unixClient) ExecuteTool(ctx context.Context, runID, agentID, toolName string, params map[string]interface{}) (map[string]interface{}, error) {
	reqParams := map[string]interface{}{
		"run_id":   runID,
		"agent_id": agentID,
		"tool":     toolName,
		"params":   params,
	}
	var result map[string]interface{}
	if err := c.call(ctx, "ExecuteTool", reqParams, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *unixClient) call(ctx context.Context, method string, params interface{}, out interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		return fmt.Errorf("dial sandbox socket %q: %w", c.socketPath, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	req := rpcRequest{
		ID:     uuid.NewString(),
		Method: method,
		Params: params,
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return err
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return err
	}

	var resp rpcResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return fmt.Errorf("sandbox error: %s", resp.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(resp.Result, out)
}

func nilIfEmpty(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func nilIfEmptyMap(m map[string]string) interface{} {
	if len(m) == 0 {
		return nil
	}
	return m
}

func nilIfZero(i int) interface{} {
	if i == 0 {
		return nil
	}
	return i
}

