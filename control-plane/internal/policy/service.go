package policy

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/openclaw/control-plane/internal/events"
)

// Policy represents the loaded policy document for an agent.
type Policy struct {
	Version   int    `yaml:"version" json:"version"`
	AgentID   string `yaml:"agent_id" json:"agent_id"`
	Filesystem struct {
		Read   []string `yaml:"read" json:"read"`
		Write  []string `yaml:"write" json:"write"`
		Delete []string `yaml:"delete" json:"delete"`
	} `yaml:"filesystem" json:"filesystem"`
	Network struct {
		AllowOutbound bool `yaml:"allow_outbound" json:"allow_outbound"`
	} `yaml:"network" json:"network"`
	Tools struct {
		Allowed []string `yaml:"allowed" json:"allowed"`
	} `yaml:"tools" json:"tools"`
	Model struct {
		Allowed bool `yaml:"allowed" json:"allowed"`
	} `yaml:"model" json:"model"`
	Resources struct {
		CPUCores      float64 `yaml:"cpu_cores" json:"cpu_cores"`
		MemoryMB      int     `yaml:"memory_mb" json:"memory_mb"`
		MaxRuntimeSec int     `yaml:"max_runtime_sec" json:"max_runtime_sec"`
	} `yaml:"resources" json:"resources"`
	Approvals struct {
		RequireFor []string `yaml:"require_for" json:"require_for"`
	} `yaml:"approvals" json:"approvals"`
}

// Store holds policies keyed by agent ID.
type Store struct {
	policies map[string]Policy

	events *events.Store
	logger *log.Logger
}

func NewStore(policyDir string, eventStore *events.Store, logger *log.Logger) (*Store, error) {
	s := &Store{
		policies: make(map[string]Policy),
		events:   eventStore,
		logger:   logger,
	}
	if err := s.loadFromDir(context.Background(), policyDir); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadFromDir(ctx context.Context, dir string) error {
	if dir == "" {
		return fmt.Errorf("policy directory is empty")
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		s.logger.Printf("policy directory %q does not exist; no policies loaded", dir)
		return nil
	}

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".yml" && ext != ".json" {
			return nil
		}
		if err := s.loadPolicyFile(ctx, path); err != nil {
			s.logger.Printf("failed to load policy %q: %v", path, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *Store) loadPolicyFile(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var p Policy
	if err := yaml.Unmarshal(data, &p); err != nil {
		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypePolicyRejected,
			Severity:  events.SeverityError,
			Summary:   "failed to parse policy",
			Payload: map[string]interface{}{
				"path":  path,
				"error": err.Error(),
			},
			Source: "policy.store",
		})
		return err
	}

	if err := validatePolicy(p); err != nil {
		_ = s.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypePolicyRejected,
			Severity:  events.SeverityError,
			Summary:   "invalid policy",
			Payload: map[string]interface{}{
				"path":  path,
				"error": err.Error(),
				"agent": p.AgentID,
			},
			Source: "policy.store",
		})
		return err
	}

	s.policies[p.AgentID] = p

	_ = s.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: time.Now().UTC(),
		Type:      events.TypePolicyLoaded,
		Severity:  events.SeverityInfo,
		Summary:   "policy loaded",
		Payload: map[string]interface{}{
			"path":  path,
			"agent": p.AgentID,
		},
		Source: "policy.store",
	})

	return nil
}

func validatePolicy(p Policy) error {
	if p.Version <= 0 {
		return fmt.Errorf("version must be > 0")
	}
	if p.AgentID == "" {
		return fmt.Errorf("agent_id is required")
	}
	// Network.allow_outbound must be false in MVP.
	if p.Network.AllowOutbound {
		return fmt.Errorf("network.allow_outbound must be false in MVP")
	}
	return nil
}

// Get returns the policy for a given agent, if any.
func (s *Store) Get(agentID string) (Policy, bool) {
	p, ok := s.policies[agentID]
	return p, ok
}

// List returns all loaded policies.
func (s *Store) List() []Policy {
	out := make([]Policy, 0, len(s.policies))
	for _, p := range s.policies {
		out = append(out, p)
	}
	return out
}

// FilesystemAllowed returns true if the given path is permitted for the action (read/write/delete)
// according to the agent's policy. Paths are matched by cleaned prefix, e.g. "/tmp/ws" allows
// "/tmp/ws/file.txt".
func (s *Store) FilesystemAllowed(agentID, action, path string) bool {
	p, ok := s.policies[agentID]
	if !ok {
		return false
	}
	if path == "" {
		return false
	}
	path = filepath.Clean(path)
	var allowed []string
	switch action {
	case "read":
		allowed = p.Filesystem.Read
	case "write":
		allowed = p.Filesystem.Write
	case "delete":
		allowed = p.Filesystem.Delete
	default:
		return false
	}
	for _, prefix := range allowed {
		if prefix == "" {
			continue
		}
		pfx := filepath.Clean(prefix)
		if pfx == "." {
			continue
		}
		// Simple prefix match with path-separator awareness.
		if path == pfx || strings.HasPrefix(path, pfx+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// ToolAllowed returns true if the named tool is explicitly allowed for the agent.
// Tools are deny-by-default; only those listed under tools.allowed are permitted.
func (s *Store) ToolAllowed(agentID, tool string) bool {
	p, ok := s.policies[agentID]
	if !ok {
		return false
	}
	for _, t := range p.Tools.Allowed {
		if t == tool {
			return true
		}
	}
	return false
}

