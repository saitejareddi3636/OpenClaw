package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"time"
)

// Type represents the kind of event being recorded.
type Type string

const (
	TypeAgentRegistered      Type = "agent.registered"
	TypeAgentValidationError Type = "agent.validation_failed"
	TypeRunCreated           Type = "run.created"
	TypeRunStarted           Type = "run.started"
	TypeRunStateChanged      Type = "run.state_changed"
	TypeRunStopped           Type = "run.stopped"
	TypeRunFailed            Type = "run.failed"
	TypeRunTimedOut          Type = "run.timed_out"
	TypePolicyAllowed        Type = "policy.allowed"
	TypePolicyDenied         Type = "policy.denied"
	TypeManifestLoaded       Type = "manifest.loaded"
	TypeManifestRejected     Type = "manifest.rejected"
	TypePolicyLoaded         Type = "policy.loaded"
	TypePolicyRejected       Type = "policy.rejected"
	TypeSandboxRequested     Type = "sandbox.requested"
	TypeToolInvoked          Type = "tool.invoked"
	TypeToolDenied           Type = "tool.denied"
)

// Severity indicates the relative importance of an event.
type Severity string

const (
	SeverityDebug Severity = "debug"
	SeverityInfo  Severity = "info"
	SeverityWarn  Severity = "warn"
	SeverityError Severity = "error"
)

// Event is the in-memory representation of an OpenClaw event.
type Event struct {
	ID        string                 `json:"id"`
	Timestamp time.Time              `json:"timestamp"`
	Type      Type                   `json:"type"`
	AgentID   *string                `json:"agent_id,omitempty"`
	RunID     *string                `json:"run_id,omitempty"`
	Severity  Severity               `json:"severity"`
	Summary   string                 `json:"summary"`
	Payload   map[string]interface{} `json:"payload,omitempty"`
	Source    string                 `json:"source"`
}

// Store persists events in SQLite and can query them.
type Store struct {
	db     *sql.DB
	logger *log.Logger
}

func NewStore(db *sql.DB, logger *log.Logger) *Store {
	return &Store{db: db, logger: logger}
}

// Append writes a new event to the database.
func (s *Store) Append(ctx context.Context, ev Event) error {
	payloadJSON := ""
	if ev.Payload != nil {
		b, err := json.Marshal(ev.Payload)
		if err != nil {
			return err
		}
		payloadJSON = string(b)
	}

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO events (id, timestamp, type, agent_id, run_id, severity, summary, payload_json, source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID,
		ev.Timestamp.UTC().Format(time.RFC3339Nano),
		string(ev.Type),
		stringPtr(ev.AgentID),
		stringPtr(ev.RunID),
		string(ev.Severity),
		ev.Summary,
		payloadJSON,
		ev.Source,
	)
	if err != nil {
		return err
	}

	return nil
}

// List returns events filtered by optional agentID and runID.
// This is intentionally simple and may be optimized later.
func (s *Store) List(ctx context.Context, agentID, runID *string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}

	q := `SELECT id, timestamp, type, agent_id, run_id, severity, summary, payload_json, source
	      FROM events`
	var args []interface{}
	where := ""
	if agentID != nil {
		where += " agent_id = ?"
		args = append(args, *agentID)
	}
	if runID != nil {
		if where != "" {
			where += " AND"
		}
		where += " run_id = ?"
		args = append(args, *runID)
	}
	if where != "" {
		q += " WHERE" + where
	}
	q += " ORDER BY timestamp DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var (
			id, ts, typ, sev, summary, payloadJSON, source string
			agentIDStr, runIDStr                            sql.NullString
		)
		if err := rows.Scan(&id, &ts, &typ, &agentIDStr, &runIDStr, &sev, &summary, &payloadJSON, &source); err != nil {
			return nil, err
		}
		parsedTime, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return nil, err
		}
		var payload map[string]interface{}
		if payloadJSON != "" {
			if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
				return nil, err
			}
		}
		ev := Event{
			ID:        id,
			Timestamp: parsedTime,
			Type:      Type(typ),
			Severity:  Severity(sev),
			Summary:   summary,
			Payload:   payload,
			Source:    source,
		}
		if agentIDStr.Valid {
			val := agentIDStr.String
			ev.AgentID = &val
		}
		if runIDStr.Valid {
			val := runIDStr.String
			ev.RunID = &val
		}
		events = append(events, ev)
	}
	return events, nil
}

func stringPtr(s *string) interface{} {
	if s == nil {
		return nil
	}
	return *s
}

