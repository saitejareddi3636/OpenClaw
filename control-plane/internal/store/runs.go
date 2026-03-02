package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/openclaw/control-plane/internal/runs"
)

// RunRow maps DB columns to Run. We use optional pointers for nullable fields.
type RunRow struct {
	ID            string
	AgentID       string
	State         string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	StartedAt     sql.NullTime
	StoppedAt     sql.NullTime
	FailureReason sql.NullString
	SandboxID     sql.NullString
	PID           sql.NullInt64
	WorkspacePath sql.NullString
	CgroupPath    sql.NullString
	ExitCode      sql.NullInt64
}

// SaveRun inserts or replaces a run row.
func SaveRun(ctx context.Context, db *sql.DB, r runs.Run) error {
	startedAt := toNullTime(r.StartedAt)
	stoppedAt := toNullTime(r.StoppedAt)
	failureReason := toNullString(r.FailureReason)
	sandboxID := toNullStringPtr(r.SandboxID)
	pid := toNullIntPtr(r.PID)
	workspacePath := toNullStringPtr(r.WorkspacePath)
	cgroupPath := toNullStringPtr(r.CgroupPath)
	exitCode := toNullIntPtr(r.ExitCode)

	_, err := db.ExecContext(ctx, `INSERT INTO runs (
		id, agent_id, state, created_at, updated_at,
		started_at, stopped_at, failure_reason,
		sandbox_id, pid, workspace_path, cgroup_path, exit_code
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		state = excluded.state,
		updated_at = excluded.updated_at,
		started_at = excluded.started_at,
		stopped_at = excluded.stopped_at,
		failure_reason = excluded.failure_reason,
		sandbox_id = excluded.sandbox_id,
		pid = excluded.pid,
		workspace_path = excluded.workspace_path,
		cgroup_path = excluded.cgroup_path,
		exit_code = excluded.exit_code`,
		r.ID, r.AgentID, string(r.State), r.CreatedAt, r.UpdatedAt,
		startedAt, stoppedAt, failureReason,
		sandboxID, pid, workspacePath, cgroupPath, exitCode,
	)
	return err
}

// GetRun loads one run by id.
func GetRun(ctx context.Context, db *sql.DB, id string) (runs.Run, bool, error) {
	var row RunRow
	err := db.QueryRowContext(ctx, `SELECT
		id, agent_id, state, created_at, updated_at,
		started_at, stopped_at, failure_reason,
		sandbox_id, pid, workspace_path, cgroup_path, exit_code
		FROM runs WHERE id = ?`,
		id,
	).Scan(
		&row.ID, &row.AgentID, &row.State, &row.CreatedAt, &row.UpdatedAt,
		&row.StartedAt, &row.StoppedAt, &row.FailureReason,
		&row.SandboxID, &row.PID, &row.WorkspacePath, &row.CgroupPath, &row.ExitCode,
	)
	if err == sql.ErrNoRows {
		return runs.Run{}, false, nil
	}
	if err != nil {
		return runs.Run{}, false, err
	}
	return runRowToRun(row), true, nil
}

// ListRuns returns all runs, newest first.
func ListRuns(ctx context.Context, db *sql.DB) ([]runs.Run, error) {
	rows, err := db.QueryContext(ctx, `SELECT
		id, agent_id, state, created_at, updated_at,
		started_at, stopped_at, failure_reason,
		sandbox_id, pid, workspace_path, cgroup_path, exit_code
		FROM runs ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runs.Run
	for rows.Next() {
		var row RunRow
		if err := rows.Scan(
			&row.ID, &row.AgentID, &row.State, &row.CreatedAt, &row.UpdatedAt,
			&row.StartedAt, &row.StoppedAt, &row.FailureReason,
			&row.SandboxID, &row.PID, &row.WorkspacePath, &row.CgroupPath, &row.ExitCode,
		); err != nil {
			return nil, err
		}
		out = append(out, runRowToRun(row))
	}
	return out, rows.Err()
}

func runRowToRun(row RunRow) runs.Run {
	r := runs.Run{
		ID:        row.ID,
		AgentID:   row.AgentID,
		State:     runs.State(row.State),
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	if row.StartedAt.Valid {
		r.StartedAt = &row.StartedAt.Time
	}
	if row.StoppedAt.Valid {
		r.StoppedAt = &row.StoppedAt.Time
	}
	if row.FailureReason.Valid {
		r.FailureReason = &row.FailureReason.String
	}
	if row.SandboxID.Valid {
		r.SandboxID = &row.SandboxID.String
	}
	if row.PID.Valid {
		p := int(row.PID.Int64)
		r.PID = &p
	}
	if row.WorkspacePath.Valid {
		r.WorkspacePath = &row.WorkspacePath.String
	}
	if row.CgroupPath.Valid {
		r.CgroupPath = &row.CgroupPath.String
	}
	if row.ExitCode.Valid {
		e := int(row.ExitCode.Int64)
		r.ExitCode = &e
	}
	return r
}

func toNullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func toNullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func toNullStringPtr(s *string) sql.NullString {
	if s == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *s, Valid: true}
}

func toNullIntPtr(i *int) sql.NullInt64 {
	if i == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*i), Valid: true}
}
