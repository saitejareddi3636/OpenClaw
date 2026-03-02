package agents

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/openclaw/control-plane/internal/events"
)

// Manifest represents the on-disk agent manifest.
type Manifest struct {
	ID          string            `yaml:"id" json:"id"`
	Name        string            `yaml:"name" json:"name"`
	Description string            `yaml:"description" json:"description"`
	Entrypoint  ManifestEntrypoint `yaml:"entrypoint" json:"entrypoint"`
	Workspace   ManifestWorkspace  `yaml:"workspace" json:"workspace"`
	Resources   ManifestResources  `yaml:"resources" json:"resources"`
	PolicyRef   string            `yaml:"policy_ref" json:"policy_ref"`
	Metadata    map[string]string `yaml:"metadata" json:"metadata"`
}

type ManifestEntrypoint struct {
	Command    []string          `yaml:"command" json:"command"`
	WorkingDir string            `yaml:"working_dir" json:"working_dir"`
	Env        map[string]string `yaml:"env" json:"env"`
}

type ManifestWorkspace struct {
	Path           string   `yaml:"path" json:"path"`
	ReadOnlyMounts []string `yaml:"read_only_mounts" json:"read_only_mounts"`
}

type ManifestResources struct {
	CPUCores     float64 `yaml:"cpu_cores" json:"cpu_cores"`
	MemoryMB     int     `yaml:"memory_mb" json:"memory_mb"`
	MaxRuntimeSec int    `yaml:"max_runtime_sec" json:"max_runtime_sec"`
}

// Agent is the normalized internal representation of an agent.
type Agent struct {
	ID          string
	Name        string
	Description string
	Manifest    Manifest
	CreatedAt   time.Time
}

// Registry provides access to loaded agents.
type Registry struct {
	agents      map[string]Agent
	manifestDir string
	events      *events.Store
	logger      *log.Logger
}

func NewRegistry(manifestDir string, eventStore *events.Store, logger *log.Logger) (*Registry, error) {
	r := &Registry{
		agents:      make(map[string]Agent),
		manifestDir: manifestDir,
		events:      eventStore,
		logger:      logger,
	}
	if err := r.loadFromDir(context.Background(), manifestDir); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) loadFromDir(ctx context.Context, dir string) error {
	if dir == "" {
		return fmt.Errorf("manifest directory is empty")
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		// Directory missing is not fatal for early development.
		r.logger.Printf("agent manifest directory %q does not exist; no agents loaded", dir)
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
		if err := r.loadManifestFile(ctx, path); err != nil {
			r.logger.Printf("failed to load agent manifest %q: %v", path, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (r *Registry) loadManifestFile(ctx context.Context, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		_ = r.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypeManifestRejected,
			Severity:  events.SeverityError,
			Summary:   "failed to parse manifest",
			Payload: map[string]interface{}{
				"path":  path,
				"error": err.Error(),
			},
			Source: "agents.registry",
		})
		return err
	}

	if err := validateManifest(m); err != nil {
		_ = r.events.Append(ctx, events.Event{
			ID:        uuid.NewString(),
			Timestamp: time.Now().UTC(),
			Type:      events.TypeManifestRejected,
			Severity:  events.SeverityError,
			Summary:   "invalid manifest",
			Payload: map[string]interface{}{
				"path":  path,
				"error": err.Error(),
				"id":    m.ID,
			},
			Source: "agents.registry",
		})
		return err
	}

	agent := Agent{
		ID:          m.ID,
		Name:        m.Name,
		Description: m.Description,
		Manifest:    m,
		CreatedAt:   time.Now().UTC(),
	}
	r.agents[agent.ID] = agent

	_ = r.events.Append(ctx, events.Event{
		ID:        uuid.NewString(),
		Timestamp: time.Now().UTC(),
		Type:      events.TypeManifestLoaded,
		Severity:  events.SeverityInfo,
		Summary:   "manifest loaded",
		Payload: map[string]interface{}{
			"path": path,
			"id":   m.ID,
		},
		Source: "agents.registry",
	})

	return nil
}

func validateManifest(m Manifest) error {
	if m.ID == "" {
		return fmt.Errorf("id is required")
	}
	if m.Name == "" {
		return fmt.Errorf("name is required")
	}
	if len(m.Entrypoint.Command) == 0 {
		return fmt.Errorf("entrypoint.command is required")
	}
	if m.Workspace.Path == "" {
		return fmt.Errorf("workspace.path is required")
	}
	if m.Resources.CPUCores <= 0 {
		return fmt.Errorf("resources.cpu_cores must be > 0")
	}
	if m.Resources.MemoryMB <= 0 {
		return fmt.Errorf("resources.memory_mb must be > 0")
	}
	if m.Resources.MaxRuntimeSec <= 0 {
		return fmt.Errorf("resources.max_runtime_sec must be > 0")
	}
	if m.PolicyRef == "" {
		return fmt.Errorf("policy_ref is required")
	}
	return nil
}

// Reload clears existing agents and reloads manifests from disk.
func (r *Registry) Reload(ctx context.Context) error {
	r.agents = make(map[string]Agent)
	return r.loadFromDir(ctx, r.manifestDir)
}

// List returns all loaded agents.
func (r *Registry) List() []Agent {
	out := make([]Agent, 0, len(r.agents))
	for _, a := range r.agents {
		out = append(out, a)
	}
	return out
}

// Get returns an agent by ID, if present.
func (r *Registry) Get(id string) (Agent, bool) {
	a, ok := r.agents[id]
	return a, ok
}

