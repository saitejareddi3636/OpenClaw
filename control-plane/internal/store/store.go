package store

import (
	"database/sql"
	"fmt"

	_ "github.com/mattn/go-sqlite3"
)

// OpenAndMigrate opens a SQLite database and applies minimal schema migrations.
// This schema is intentionally simple and may evolve in later phases.
func OpenAndMigrate(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	if err := applyMigrations(db); err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}

func applyMigrations(db *sql.DB) error {
	stmts := []string{
		// Agents table tracks known agents as loaded from manifests.
		`CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT,
			policy_ref TEXT,
			created_at TEXT NOT NULL
		);`,
		// Policies table tracks known policies as loaded from files.
		`CREATE TABLE IF NOT EXISTS policies (
			id TEXT PRIMARY KEY,
			version INTEGER NOT NULL,
			agent_id TEXT NOT NULL,
			raw_json TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		// Runs table tracks agent runs and their lifecycle.
		`CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL,
			state TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			started_at TEXT,
			stopped_at TEXT,
			failure_reason TEXT,
			sandbox_id TEXT,
			pid INTEGER,
			workspace_path TEXT,
			cgroup_path TEXT,
			exit_code INTEGER
		);`,
		// Events table stores structured events in JSON for flexibility.
		`CREATE TABLE IF NOT EXISTS events (
			id TEXT PRIMARY KEY,
			timestamp TEXT NOT NULL,
			type TEXT NOT NULL,
			agent_id TEXT,
			run_id TEXT,
			severity TEXT,
			summary TEXT,
			payload_json TEXT,
			source TEXT
		);`,
	}

	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("apply migration: %w", err)
		}
	}

	// Add run columns if they were missing (existing DBs from before Phase 5).
	for _, col := range []string{
		"ALTER TABLE runs ADD COLUMN sandbox_id TEXT",
		"ALTER TABLE runs ADD COLUMN pid INTEGER",
		"ALTER TABLE runs ADD COLUMN workspace_path TEXT",
		"ALTER TABLE runs ADD COLUMN cgroup_path TEXT",
		"ALTER TABLE runs ADD COLUMN exit_code INTEGER",
	} {
		_, _ = db.Exec(col) // ignore duplicate column name
	}

	return nil
}

