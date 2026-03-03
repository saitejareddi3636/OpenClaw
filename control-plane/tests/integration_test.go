// Integration tests for the control plane API and run lifecycle.
// Run with: go test -v ./tests -run Integration
package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openclaw/control-plane/internal/agents"
	"github.com/openclaw/control-plane/internal/api"
	"github.com/openclaw/control-plane/internal/events"
	"github.com/openclaw/control-plane/internal/policy"
	"github.com/openclaw/control-plane/internal/runs"
	"github.com/openclaw/control-plane/internal/sandbox"
	"github.com/openclaw/control-plane/internal/store"
	"github.com/openclaw/control-plane/internal/tools"
)

func TestIntegration_HealthAndAgents(t *testing.T) {
	dir := t.TempDir()
	agentsDir := filepath.Join(dir, "agents")
	policiesDir := filepath.Join(dir, "policies")
	_ = os.MkdirAll(agentsDir, 0755)
	_ = os.MkdirAll(policiesDir, 0755)

	agentYaml := []byte(`
id: test-agent
name: Test Agent
description: ""
entrypoint:
  command: ["/bin/true"]
  working_dir: ""
  env: {}
workspace:
  path: /tmp/ws
  read_only_mounts: []
resources:
  cpu_cores: 0.5
  memory_mb: 128
  max_runtime_sec: 60
policy_ref: test-agent
`)
	policyYaml := []byte(`
version: 1
agent_id: test-agent
network:
  allow_outbound: false
`)
	_ = os.WriteFile(filepath.Join(agentsDir, "agent.yaml"), agentYaml, 0644)
	_ = os.WriteFile(filepath.Join(policiesDir, "policy.yaml"), policyYaml, 0644)

	db, err := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	eventStore := events.NewStore(db, nil)
	agentReg, err := agents.NewRegistry(agentsDir, eventStore, nil)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	policyStore, err := policy.NewStore(policiesDir, eventStore, nil)
	if err != nil {
		t.Fatalf("policy store: %v", err)
	}
	runStore, err := runs.NewStore(db, eventStore, nil)
	if err != nil {
		t.Fatalf("run store: %v", err)
	}
	sandboxClient := sandbox.NewStubClient(eventStore, nil)
	toolReg := tools.NewRegistry()
	runSvc := runs.NewService(runStore, agentReg, policyStore, sandboxClient, toolReg, eventStore, nil)
	mux := api.NewRouter(agentReg, policyStore, runSvc, toolReg, eventStore, nil)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	base := srv.URL

	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health: got %d", resp.StatusCode)
	}

	resp, err = http.Get(base + "/agents")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Errorf("agents list: got %d", resp.StatusCode)
	}
	var list []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(list) == 0 {
		t.Error("expected at least one agent")
	}

	body, _ := json.Marshal(map[string]string{"agent_id": "test-agent"})
	resp, err = http.Post(base+"/runs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		resp.Body.Close()
		t.Errorf("run create: got %d", resp.StatusCode)
	}
	var run map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	runID, _ := run["id"].(string)
	if runID == "" {
		t.Error("run id empty")
	}

	resp, err = http.Get(base + "/runs")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Errorf("runs list: got %d", resp.StatusCode)
	}
	var runsList []map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runsList); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(runsList) < 1 {
		t.Error("expected at least one run")
	}

	resp, err = http.Get(base + "/runs/" + runID)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("run get: got %d", resp.StatusCode)
	}

	resp, err = http.Get(base + "/events")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("events: got %d", resp.StatusCode)
	}
}

func TestIntegration_RunPersistence(t *testing.T) {
	dir := t.TempDir()
	agentsDir := filepath.Join(dir, "agents")
	policiesDir := filepath.Join(dir, "policies")
	_ = os.MkdirAll(agentsDir, 0755)
	_ = os.MkdirAll(policiesDir, 0755)
	agentYaml := []byte(`
id: persist-agent
name: Persist Agent
entrypoint:
  command: ["/bin/true"]
workspace:
  path: /tmp/ws
resources:
  cpu_cores: 0.5
  memory_mb: 128
  max_runtime_sec: 60
policy_ref: persist-agent
`)
	policyYaml := []byte("version: 1\nagent_id: persist-agent\nnetwork:\n  allow_outbound: false\n")
	_ = os.WriteFile(filepath.Join(agentsDir, "a.yaml"), agentYaml, 0644)
	_ = os.WriteFile(filepath.Join(policiesDir, "p.yaml"), policyYaml, 0644)

	dbPath := filepath.Join(dir, "runs.db")
	db, err := store.OpenAndMigrate(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.Close()

	db2, _ := store.OpenAndMigrate(dbPath)
	defer db2.Close()
	eventStore := events.NewStore(db2, nil)
	agentReg, _ := agents.NewRegistry(agentsDir, eventStore, nil)
	policyStore, _ := policy.NewStore(policiesDir, eventStore, nil)
	runStore, err := runs.NewStore(db2, eventStore, nil)
	if err != nil {
		t.Fatalf("run store: %v", err)
	}
	stub := sandbox.NewStubClient(eventStore, nil)
	toolReg := tools.NewRegistry()
	runSvc := runs.NewService(runStore, agentReg, policyStore, stub, toolReg, eventStore, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	run, err := runSvc.CreateRun(ctx, "persist-agent")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if run.ID == "" {
		t.Error("run id empty")
	}

	db3, _ := store.OpenAndMigrate(dbPath)
	defer db3.Close()
	eventStore2 := events.NewStore(db3, nil)
	runStore2, err := runs.NewStore(db3, eventStore2, nil)
	if err != nil {
		t.Fatalf("run store 2: %v", err)
	}
	runSvc2 := runs.NewService(runStore2, agentReg, policyStore, stub, toolReg, eventStore2, nil)
	list := runSvc2.List()
	var found bool
	for _, r := range list {
		if r.ID == run.ID {
			found = true
			break
		}
	}
	if !found {
		t.Error("run not found after reloading store from DB")
	}
}

// TestIntegration_PolicyEnforcement verifies that runtime policy checks actually block
// actions (tool allowlist and filesystem workspace path) rather than just validating
// documents at load time.
func TestIntegration_PolicyEnforcement(t *testing.T) {
	dir := t.TempDir()
	agentsDir := filepath.Join(dir, "agents")
	policiesDir := filepath.Join(dir, "policies")
	_ = os.MkdirAll(agentsDir, 0755)
	_ = os.MkdirAll(policiesDir, 0755)

	// Agent allowed by policy: shell.exec is explicitly allowed and workspace path
	// is present in filesystem.read/write.
	agentAllowed := []byte(`
id: allowed-agent
name: Allowed Agent
entrypoint:
  command: ["/bin/true"]
  working_dir: ""
  env: {}
workspace:
  path: /tmp/allowed-ws
resources:
  cpu_cores: 0.5
  memory_mb: 64
  max_runtime_sec: 10
policy_ref: allowed-agent
`)
	policyAllowed := []byte(`
version: 1
agent_id: allowed-agent
filesystem:
  read: ["/tmp/allowed-ws"]
  write: ["/tmp/allowed-ws"]
  delete: []
network:
  allow_outbound: false
tools:
  allowed: ["shell.exec"]
`)

	// Agent denied by policy: shell.exec not in tools.allowed and workspace path
	// is not listed in filesystem.*.
	agentDenied := []byte(`
id: denied-agent
name: Denied Agent
entrypoint:
  command: ["/bin/true"]
  working_dir: ""
  env: {}
workspace:
  path: /tmp/denied-ws
resources:
  cpu_cores: 0.5
  memory_mb: 64
  max_runtime_sec: 10
policy_ref: denied-agent
`)
	policyDenied := []byte(`
version: 1
agent_id: denied-agent
filesystem:
  read: []
  write: []
  delete: []
network:
  allow_outbound: false
tools:
  allowed: []
`)

	if err := os.WriteFile(filepath.Join(agentsDir, "allowed.yaml"), agentAllowed, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policiesDir, "allowed.yaml"), policyAllowed, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "denied.yaml"), agentDenied, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policiesDir, "denied.yaml"), policyDenied, 0644); err != nil {
		t.Fatal(err)
	}

	db, err := store.OpenAndMigrate(filepath.Join(dir, "policy.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	eventStore := events.NewStore(db, nil)
	agentReg, err := agents.NewRegistry(agentsDir, eventStore, nil)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	policyStore, err := policy.NewStore(policiesDir, eventStore, nil)
	if err != nil {
		t.Fatalf("policy store: %v", err)
	}
	runStore, err := runs.NewStore(db, eventStore, nil)
	if err != nil {
		t.Fatalf("run store: %v", err)
	}
	stub := sandbox.NewStubClient(eventStore, nil)
	toolReg := tools.NewRegistry()
	runSvc := runs.NewService(runStore, agentReg, policyStore, stub, toolReg, eventStore, nil)
	mux := api.NewRouter(agentReg, policyStore, runSvc, toolReg, eventStore, nil)

	srv := httptest.NewServer(mux)
	defer srv.Close()

	base := srv.URL

	// Allowed agent should succeed.
	body, _ := json.Marshal(map[string]string{"agent_id": "allowed-agent"})
	resp, err := http.Post(base+"/runs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		resp.Body.Close()
		t.Fatalf("allowed run create: expected 201, got %d", resp.StatusCode)
	}
	var runCreate map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&runCreate); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	runID, _ := runCreate["id"].(string)
	if runID == "" {
		t.Fatal("run id empty")
	}

	// Tool invoke: allowed tool (shell.exec is in policy) succeeds; denied tool (filesystem.read_file not in policy) returns 403.
	toolBody, _ := json.Marshal(map[string]interface{}{"tool": "shell.exec", "params": map[string]string{"command": "true"}})
	req, _ := http.NewRequest(http.MethodPost, base+"/runs/"+runID+"/tools/invoke", bytes.NewReader(toolBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("tool invoke (allowed): expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	toolBody, _ = json.Marshal(map[string]interface{}{"tool": "filesystem.read_file", "params": map[string]string{"path": "x"}})
	req, _ = http.NewRequest(http.MethodPost, base+"/runs/"+runID+"/tools/invoke", bytes.NewReader(toolBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		resp.Body.Close()
		t.Fatalf("tool invoke (denied): expected 403, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Denied agent should be blocked by runtime policy enforcement.
	body, _ = json.Marshal(map[string]string{"agent_id": "denied-agent"})
	resp, err = http.Post(base+"/runs", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == http.StatusCreated {
		resp.Body.Close()
		t.Fatalf("denied run create: expected non-201 status, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Ensure we emitted at least one policy.denied event for denied-agent.
	resp, err = http.Get(base + "/events?agent_id=denied-agent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events list: expected 200, got %d", resp.StatusCode)
	}
	var evts []events.Event
	if err := json.NewDecoder(resp.Body).Decode(&evts); err != nil {
		t.Fatal(err)
	}
	var foundDenied bool
	for _, ev := range evts {
		if ev.Type == events.TypePolicyDenied {
			foundDenied = true
			break
		}
	}
	if !foundDenied {
		t.Errorf("expected at least one policy.denied event for denied-agent")
	}
}
