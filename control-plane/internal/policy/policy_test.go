package policy

import (
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/openclaw/control-plane/internal/events"
	"github.com/openclaw/control-plane/internal/store"
)

func TestValidatePolicy(t *testing.T) {
	tests := []struct {
		name    string
		p       Policy
		wantErr bool
	}{
		{
			name: "valid",
			p: Policy{
				Version: 1,
				AgentID: "test-agent",
				Network: struct {
					AllowOutbound bool `yaml:"allow_outbound" json:"allow_outbound"`
				}{AllowOutbound: false},
			},
			wantErr: false,
		},
		{
			name: "version zero",
			p: Policy{
				Version: 0,
				AgentID: "test-agent",
				Network: struct {
					AllowOutbound bool `yaml:"allow_outbound" json:"allow_outbound"`
				}{},
			},
			wantErr: true,
		},
		{
			name: "empty agent_id",
			p: Policy{
				Version: 1,
				AgentID: "",
				Network: struct {
					AllowOutbound bool `yaml:"allow_outbound" json:"allow_outbound"`
				}{},
			},
			wantErr: true,
		},
		{
			name: "allow_outbound true (MVP violation)",
			p: Policy{
				Version: 1,
				AgentID: "test-agent",
				Network: struct {
					AllowOutbound bool `yaml:"allow_outbound" json:"allow_outbound"`
				}{AllowOutbound: true},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePolicy(tt.p)
			if (err != nil) != tt.wantErr {
				t.Errorf("validatePolicy() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestStore_Get_List(t *testing.T) {
	dir := t.TempDir()
	content := []byte(`version: 1
agent_id: echo-agent
network:
  allow_outbound: false
`)
	if err := os.WriteFile(filepath.Join(dir, "echo-agent.yaml"), content, 0644); err != nil {
		t.Fatal(err)
	}

	db, err := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eventStore := events.NewStore(db, log.New(os.Stderr, "", 0))

	s, err := NewStore(dir, eventStore, log.New(os.Stderr, "", 0))
	if err != nil {
		t.Fatal(err)
	}

	p, ok := s.Get("echo-agent")
	if !ok {
		t.Error("Get(echo-agent) should find policy")
	}
	if p.AgentID != "echo-agent" || p.Version != 1 {
		t.Errorf("policy mismatch: agent_id=%q version=%d", p.AgentID, p.Version)
	}

	_, ok = s.Get("nonexistent")
	if ok {
		t.Error("Get(nonexistent) should not find policy")
	}

	list := s.List()
	if len(list) != 1 || list[0].AgentID != "echo-agent" {
		t.Errorf("List() = %v", list)
	}
}

func TestStore_RejectsInvalidPolicy(t *testing.T) {
	dir := t.TempDir()
	content := []byte(`version: 1
agent_id: bad-agent
network:
  allow_outbound: true
`)
	if err := os.WriteFile(filepath.Join(dir, "bad-agent.yaml"), content, 0644); err != nil {
		t.Fatal(err)
	}

	db, _ := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	defer db.Close()
	eventStore := events.NewStore(db, log.New(os.Stderr, "", 0))

	s, err := NewStore(dir, eventStore, log.New(os.Stderr, "", 0))
	if err != nil {
		t.Fatal(err)
	}

	_, ok := s.Get("bad-agent")
	if ok {
		t.Error("invalid policy (allow_outbound=true) should not be loaded")
	}
}

func TestStore_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	db, _ := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	defer db.Close()
	eventStore := events.NewStore(db, log.New(os.Stderr, "", 0))

	s, err := NewStore(dir, eventStore, log.New(os.Stderr, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 0 {
		t.Error("empty dir should yield empty list")
	}
}

func TestStore_NonexistentDir(t *testing.T) {
	dir := t.TempDir()
	db, _ := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	defer db.Close()
	eventStore := events.NewStore(db, log.New(os.Stderr, "", 0))

	s, err := NewStore("/nonexistent/path/12345", eventStore, log.New(os.Stderr, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	// Nonexistent dir is treated as "no policies loaded", not error
	if len(s.List()) != 0 {
		t.Error("nonexistent dir should yield empty list")
	}
}

func TestStore_EmptyDirPath(t *testing.T) {
	dir := t.TempDir()
	db, _ := store.OpenAndMigrate(filepath.Join(dir, "test.db"))
	defer db.Close()
	eventStore := events.NewStore(db, log.New(os.Stderr, "", 0))

	_, err := NewStore("", eventStore, log.New(os.Stderr, "", 0))
	if err == nil {
		t.Error("empty policy dir should return error")
	}
}
