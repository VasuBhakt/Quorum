// Package store defines the persistence abstractions, domain records, and durable storage
// engines (SQLite and In-Memory) for the Quorum incident response agent.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"quorum/agent/internal/a2a"
)

// SQLiteStore is a durable, embedded SQL implementation of Store using pure Go SQLite (modernc.org/sqlite).
// Requires zero CGO compilation, works on all platforms (Windows, Linux, Alpine Docker with CGO_ENABLED=0),
// and provides ACID transactional guarantees.
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore initializes a SQLite database connection at the specified filePath,
// executes schema migrations, and configures WAL mode and connection pooling.
// To use an in-memory SQLite database, pass ":memory:" as the filePath.
func NewSQLiteStore(filePath string) (*SQLiteStore, error) {
	dsn := filePath
	if filePath != ":memory:" {
		dsn = fmt.Sprintf("%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", filePath)
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database: %w", err)
	}

	// Optimize connection pool for embedded SQLite
	db.SetMaxOpenConns(1) // Single writer ensures zero lock contention in WAL mode
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	store := &SQLiteStore{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sqlite migration failed: %w", err)
	}

	return store, nil
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	schema := `
	CREATE TABLE IF NOT EXISTS tasks (
		id TEXT PRIMARY KEY,
		context_id TEXT NOT NULL,
		installation_id TEXT,
		cloud_id TEXT,
		user_account_id TEXT,
		state TEXT NOT NULL,
		status_message TEXT,
		artifacts TEXT,
		metadata TEXT,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_tasks_context ON tasks(context_id);
	CREATE INDEX IF NOT EXISTS idx_tasks_cloud_user ON tasks(cloud_id, user_account_id);

	CREATE TABLE IF NOT EXISTS events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id TEXT NOT NULL,
		sequence INTEGER NOT NULL,
		payload TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_events_task_seq ON events(task_id, sequence);

	CREATE TABLE IF NOT EXISTS audit_logs (
		id TEXT PRIMARY KEY,
		installation_id TEXT NOT NULL,
		cloud_id TEXT NOT NULL,
		user_account_id TEXT NOT NULL,
		context_id TEXT NOT NULL,
		task_id TEXT NOT NULL,
		event_type TEXT NOT NULL,
		actor_id TEXT NOT NULL,
		details TEXT,
		created_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_audit_task ON audit_logs(task_id);
	CREATE INDEX IF NOT EXISTS idx_audit_cloud_context ON audit_logs(cloud_id, context_id);

	CREATE TABLE IF NOT EXISTS idempotency_keys (
		installation_id TEXT NOT NULL,
		cloud_id TEXT NOT NULL,
		user_account_id TEXT NOT NULL,
		message_id TEXT NOT NULL,
		task_id TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		PRIMARY KEY (installation_id, cloud_id, user_account_id, message_id)
	);

	CREATE TABLE IF NOT EXISTS installations (
		installation_id TEXT PRIMARY KEY,
		cloud_id TEXT NOT NULL,
		api_base_url TEXT NOT NULL,
		environment_type TEXT,
		active INTEGER NOT NULL DEFAULT 1,
		installed_at DATETIME NOT NULL,
		uninstalled_at DATETIME
	);

	CREATE INDEX IF NOT EXISTS idx_installations_cloud ON installations(cloud_id);

	CREATE TABLE IF NOT EXISTS sample_incidents (
		installation_id TEXT NOT NULL,
		cloud_id TEXT NOT NULL,
		user_account_id TEXT NOT NULL,
		project_key TEXT NOT NULL,
		issue_key TEXT NOT NULL,
		issue_id TEXT,
		service TEXT NOT NULL,
		active_deployment TEXT NOT NULL,
		environment_state TEXT NOT NULL,
		reset_at DATETIME,
		updated_at DATETIME NOT NULL,
		PRIMARY KEY (installation_id, cloud_id, user_account_id)
	);
	`
	_, err := s.db.ExecContext(ctx, schema)
	return err
}

// SaveTask persists or upserts a TaskRecord in SQLite.
func (s *SQLiteStore) SaveTask(ctx context.Context, task *TaskRecord) error {
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now

	var statusMsgJSON, artifactsJSON, metadataJSON string
	if task.StatusMessage != nil {
		b, _ := json.Marshal(task.StatusMessage)
		statusMsgJSON = string(b)
	}
	if len(task.Artifacts) > 0 {
		b, _ := json.Marshal(task.Artifacts)
		artifactsJSON = string(b)
	}
	if len(task.Metadata) > 0 {
		b, _ := json.Marshal(task.Metadata)
		metadataJSON = string(b)
	}

	query := `
	INSERT INTO tasks (
		id, context_id, installation_id, cloud_id, user_account_id,
		state, status_message, artifacts, metadata, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		state = excluded.state,
		status_message = excluded.status_message,
		artifacts = excluded.artifacts,
		metadata = excluded.metadata,
		updated_at = excluded.updated_at;
	`

	_, err := s.db.ExecContext(ctx, query,
		task.ID, task.ContextID, task.InstallationID, task.CloudID, task.UserAccountID,
		task.State, statusMsgJSON, artifactsJSON, metadataJSON,
		task.CreatedAt.Format(time.RFC3339Nano), task.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

// GetTask retrieves a TaskRecord by taskID from SQLite.
func (s *SQLiteStore) GetTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	query := `
	SELECT id, context_id, installation_id, cloud_id, user_account_id,
	       state, status_message, artifacts, metadata, created_at, updated_at
	FROM tasks WHERE id = ?;
	`

	var r TaskRecord
	var statusMsgJSON, artifactsJSON, metadataJSON, createdAtStr, updatedAtStr sql.NullString

	err := s.db.QueryRowContext(ctx, query, taskID).Scan(
		&r.ID, &r.ContextID, &r.InstallationID, &r.CloudID, &r.UserAccountID,
		&r.State, &statusMsgJSON, &artifactsJSON, &metadataJSON, &createdAtStr, &updatedAtStr,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task failed: %w", err)
	}

	if statusMsgJSON.Valid && statusMsgJSON.String != "" {
		var msg a2a.Message
		if err := json.Unmarshal([]byte(statusMsgJSON.String), &msg); err == nil {
			r.StatusMessage = &msg
		}
	}
	if artifactsJSON.Valid && artifactsJSON.String != "" {
		_ = json.Unmarshal([]byte(artifactsJSON.String), &r.Artifacts)
	}
	if metadataJSON.Valid && metadataJSON.String != "" {
		_ = json.Unmarshal([]byte(metadataJSON.String), &r.Metadata)
	}
	if createdAtStr.Valid {
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
	}
	if updatedAtStr.Valid {
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
	}

	return &r, nil
}

// UpdateTaskStatus updates a task's state and optional message.
func (s *SQLiteStore) UpdateTaskStatus(ctx context.Context, taskID string, state string, msg *a2a.Message) (*TaskRecord, error) {
	now := time.Now().UTC()
	var statusMsgJSON *string
	if msg != nil {
		b, _ := json.Marshal(msg)
		str := string(b)
		statusMsgJSON = &str
	}

	query := `
	UPDATE tasks
	SET state = ?, status_message = COALESCE(?, status_message), updated_at = ?
	WHERE id = ?;
	`

	res, err := s.db.ExecContext(ctx, query, state, statusMsgJSON, now.Format(time.RFC3339Nano), taskID)
	if err != nil {
		return nil, err
	}
	rows, err := res.RowsAffected()
	if err != nil || rows == 0 {
		return nil, ErrNotFound
	}

	return s.GetTask(ctx, taskID)
}

// CancelTask marks an active task as TASK_STATE_CANCELED. Returns ErrTaskNotCancelable if terminal.
func (s *SQLiteStore) CancelTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}

	if a2a.IsTerminal(task.State) {
		return nil, fmt.Errorf("%w: current state is %s", ErrTaskNotCancelable, task.State)
	}

	cancelMsg := a2a.MakeMessage("ROLE_AGENT", "Task was canceled by request.", task.ID, task.ContextID)
	return s.UpdateTaskStatus(ctx, taskID, a2a.TaskStateCanceled, cancelMsg)
}

// GetActiveTaskForContext finds the active (non-terminal) task belonging to contextID.
func (s *SQLiteStore) GetActiveTaskForContext(ctx context.Context, contextID string) (*TaskRecord, error) {
	query := `
	SELECT id, context_id, installation_id, cloud_id, user_account_id,
	       state, status_message, artifacts, metadata, created_at, updated_at
	FROM tasks
	WHERE context_id = ?
	  AND state NOT IN (?, ?, ?, ?)
	LIMIT 1;
	`

	var r TaskRecord
	var statusMsgJSON, artifactsJSON, metadataJSON, createdAtStr, updatedAtStr sql.NullString

	err := s.db.QueryRowContext(ctx, query, contextID,
		a2a.TaskStateCompleted, a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected,
	).Scan(
		&r.ID, &r.ContextID, &r.InstallationID, &r.CloudID, &r.UserAccountID,
		&r.State, &statusMsgJSON, &artifactsJSON, &metadataJSON, &createdAtStr, &updatedAtStr,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	if statusMsgJSON.Valid && statusMsgJSON.String != "" {
		var msg a2a.Message
		_ = json.Unmarshal([]byte(statusMsgJSON.String), &msg)
		r.StatusMessage = &msg
	}
	if artifactsJSON.Valid && artifactsJSON.String != "" {
		_ = json.Unmarshal([]byte(artifactsJSON.String), &r.Artifacts)
	}
	if metadataJSON.Valid && metadataJSON.String != "" {
		_ = json.Unmarshal([]byte(metadataJSON.String), &r.Metadata)
	}
	if createdAtStr.Valid {
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
	}
	if updatedAtStr.Valid {
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
	}

	return &r, nil
}

// GetTasksForContext retrieves all tasks for contextID ordered by created_at ascending.
func (s *SQLiteStore) GetTasksForContext(ctx context.Context, contextID string) ([]*TaskRecord, error) {
	query := `
	SELECT id, context_id, installation_id, cloud_id, user_account_id,
	       state, status_message, artifacts, metadata, created_at, updated_at
	FROM tasks
	WHERE context_id = ?
	ORDER BY created_at ASC;
	`

	rows, err := s.db.QueryContext(ctx, query, contextID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*TaskRecord
	for rows.Next() {
		var r TaskRecord
		var statusMsgJSON, artifactsJSON, metadataJSON, createdAtStr, updatedAtStr sql.NullString

		if err := rows.Scan(
			&r.ID, &r.ContextID, &r.InstallationID, &r.CloudID, &r.UserAccountID,
			&r.State, &statusMsgJSON, &artifactsJSON, &metadataJSON, &createdAtStr, &updatedAtStr,
		); err != nil {
			return nil, err
		}

		if statusMsgJSON.Valid && statusMsgJSON.String != "" {
			var msg a2a.Message
			_ = json.Unmarshal([]byte(statusMsgJSON.String), &msg)
			r.StatusMessage = &msg
		}
		if artifactsJSON.Valid && artifactsJSON.String != "" {
			_ = json.Unmarshal([]byte(artifactsJSON.String), &r.Artifacts)
		}
		if metadataJSON.Valid && metadataJSON.String != "" {
			_ = json.Unmarshal([]byte(metadataJSON.String), &r.Metadata)
		}
		if createdAtStr.Valid {
			r.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
		}
		if updatedAtStr.Valid {
			r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
		}

		results = append(results, &r)
	}
	return results, rows.Err()
}

// AppendEvent appends an SSE event to the task's event stream.
func (s *SQLiteStore) AppendEvent(ctx context.Context, taskID string, payload a2a.StreamResponse) (int, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal event payload: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var nextSeq int
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence), 0) + 1 FROM events WHERE task_id = ?", taskID).Scan(&nextSeq)
	if err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx,
		"INSERT INTO events (task_id, sequence, payload, created_at) VALUES (?, ?, ?, ?)",
		taskID, nextSeq, string(b), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	return nextSeq, nil
}

// GetEvents retrieves all historical SSE payloads emitted for taskID in sequence order.
func (s *SQLiteStore) GetEvents(ctx context.Context, taskID string) ([]a2a.StreamResponse, error) {
	query := "SELECT payload FROM events WHERE task_id = ? ORDER BY sequence ASC"
	rows, err := s.db.QueryContext(ctx, query, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []a2a.StreamResponse
	for rows.Next() {
		var payloadJSON string
		if err := rows.Scan(&payloadJSON); err != nil {
			return nil, err
		}

		var ev a2a.StreamResponse
		if err := json.Unmarshal([]byte(payloadJSON), &ev); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

// AppendAudit records an immutable audit entry in the audit_logs table.
func (s *SQLiteStore) AppendAudit(ctx context.Context, audit *AuditRecord) error {
	now := time.Now().UTC()
	if audit.CreatedAt.IsZero() {
		audit.CreatedAt = now
	}

	var detailsJSON string
	if len(audit.Details) > 0 {
		b, _ := json.Marshal(audit.Details)
		detailsJSON = string(b)
	}

	query := `
	INSERT INTO audit_logs (
		id, installation_id, cloud_id, user_account_id, context_id,
		task_id, event_type, actor_id, details, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`

	_, err := s.db.ExecContext(ctx, query,
		audit.ID, audit.InstallationID, audit.CloudID, audit.UserAccountID, audit.ContextID,
		audit.TaskID, audit.EventType, audit.ActorID, detailsJSON, audit.CreatedAt.Format(time.RFC3339Nano),
	)
	return err
}

// GetAuditLog retrieves all audit records associated with taskID in chronological order.
func (s *SQLiteStore) GetAuditLog(ctx context.Context, taskID string) ([]*AuditRecord, error) {
	query := `
	SELECT id, installation_id, cloud_id, user_account_id, context_id,
	       task_id, event_type, actor_id, details, created_at
	FROM audit_logs
	WHERE task_id = ?
	ORDER BY created_at ASC;
	`

	rows, err := s.db.QueryContext(ctx, query, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*AuditRecord
	for rows.Next() {
		var a AuditRecord
		var detailsJSON, createdAtStr sql.NullString

		if err := rows.Scan(
			&a.ID, &a.InstallationID, &a.CloudID, &a.UserAccountID, &a.ContextID,
			&a.TaskID, &a.EventType, &a.ActorID, &detailsJSON, &createdAtStr,
		); err != nil {
			return nil, err
		}

		if detailsJSON.Valid && detailsJSON.String != "" {
			_ = json.Unmarshal([]byte(detailsJSON.String), &a.Details)
		}
		if createdAtStr.Valid {
			a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
		}

		results = append(results, &a)
	}
	return results, rows.Err()
}

// GetTaskByMessageID retrieves the taskID recorded for (tenant, user, messageID) in SQLite.
func (s *SQLiteStore) GetTaskByMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID string) (string, error) {
	var existingTaskID string
	err := s.db.QueryRowContext(ctx, `
		SELECT task_id FROM idempotency_keys
		WHERE installation_id = ? AND cloud_id = ? AND user_account_id = ? AND message_id = ?`,
		installationID, cloudID, userAccountID, messageID,
	).Scan(&existingTaskID)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return existingTaskID, nil
}

// RegisterMessageID atomically records (tenant, user, messageID) -> taskID in SQLite.
// If the key already exists, returns (existingTaskID, false, nil) without overwriting.
func (s *SQLiteStore) RegisterMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID, taskID string) (string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO idempotency_keys (
			installation_id, cloud_id, user_account_id, message_id, task_id, created_at
		) VALUES (?, ?, ?, ?, ?, ?)`,
		installationID, cloudID, userAccountID, messageID, taskID, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return "", false, err
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return "", false, err
	}
	if rows == 1 {
		if err := tx.Commit(); err != nil {
			return "", false, err
		}
		return "", true, nil
	}

	var existingTaskID string
	err = tx.QueryRowContext(ctx, `
		SELECT task_id FROM idempotency_keys
		WHERE installation_id = ? AND cloud_id = ? AND user_account_id = ? AND message_id = ?`,
		installationID, cloudID, userAccountID, messageID,
	).Scan(&existingTaskID)
	if err != nil {
		return "", false, err
	}
	return existingTaskID, false, nil
}

// GetTaskScoped retrieves a task from SQLite only if it belongs to scope.
func (s *SQLiteStore) GetTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	rec, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !scope.Matches(rec.InstallationID, rec.CloudID, rec.UserAccountID) {
		return nil, ErrTenantMismatch
	}
	return rec, nil
}

// UpdateTaskStatusScoped updates a task's status in SQLite only if it belongs to scope.
func (s *SQLiteStore) UpdateTaskStatusScoped(ctx context.Context, scope Scope, taskID string, state string, msg *a2a.Message) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	existing, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !scope.Matches(existing.InstallationID, existing.CloudID, existing.UserAccountID) {
		return nil, ErrTenantMismatch
	}

	now := time.Now().UTC()
	var statusMsgJSON *string
	if msg != nil {
		b, _ := json.Marshal(msg)
		str := string(b)
		statusMsgJSON = &str
	}

	res, err := s.db.ExecContext(ctx, `
		UPDATE tasks
		SET state = ?, status_message = COALESCE(?, status_message), updated_at = ?
		WHERE id = ? AND installation_id = ? AND cloud_id = ? AND user_account_id = ?`,
		state, statusMsgJSON, now.Format(time.RFC3339Nano),
		taskID, scope.InstallationID, scope.CloudID, scope.UserAccountID,
	)
	if err != nil {
		return nil, err
	}
	if rows, err := res.RowsAffected(); err != nil || rows == 0 {
		return nil, ErrTenantMismatch
	}
	return s.GetTaskScoped(ctx, scope, taskID)
}

// CancelTaskScoped cancels an active task in SQLite only if it belongs to scope.
func (s *SQLiteStore) CancelTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	task, err := s.GetTaskScoped(ctx, scope, taskID)
	if err != nil {
		return nil, err
	}
	if a2a.IsTerminal(task.State) {
		return nil, fmt.Errorf("%w: current state is %s", ErrTaskNotCancelable, task.State)
	}
	cancelMsg := a2a.MakeMessage("ROLE_AGENT", "Task was canceled by request.", task.ID, task.ContextID)
	return s.UpdateTaskStatusScoped(ctx, scope, taskID, a2a.TaskStateCanceled, cancelMsg)
}

// GetActiveTaskForContextScoped returns the active task for contextID owned by scope.
func (s *SQLiteStore) GetActiveTaskForContextScoped(ctx context.Context, scope Scope, contextID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	query := `
	SELECT id, context_id, installation_id, cloud_id, user_account_id,
	       state, status_message, artifacts, metadata, created_at, updated_at
	FROM tasks
	WHERE context_id = ?
	  AND installation_id = ? AND cloud_id = ? AND user_account_id = ?
	  AND state NOT IN (?, ?, ?, ?)
	LIMIT 1;`

	var r TaskRecord
	var statusMsgJSON, artifactsJSON, metadataJSON, createdAtStr, updatedAtStr sql.NullString

	err := s.db.QueryRowContext(ctx, query, contextID,
		scope.InstallationID, scope.CloudID, scope.UserAccountID,
		a2a.TaskStateCompleted, a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected,
	).Scan(
		&r.ID, &r.ContextID, &r.InstallationID, &r.CloudID, &r.UserAccountID,
		&r.State, &statusMsgJSON, &artifactsJSON, &metadataJSON, &createdAtStr, &updatedAtStr,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if statusMsgJSON.Valid && statusMsgJSON.String != "" {
		var msg a2a.Message
		_ = json.Unmarshal([]byte(statusMsgJSON.String), &msg)
		r.StatusMessage = &msg
	}
	if artifactsJSON.Valid && artifactsJSON.String != "" {
		_ = json.Unmarshal([]byte(artifactsJSON.String), &r.Artifacts)
	}
	if metadataJSON.Valid && metadataJSON.String != "" {
		_ = json.Unmarshal([]byte(metadataJSON.String), &r.Metadata)
	}
	if createdAtStr.Valid {
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
	}
	if updatedAtStr.Valid {
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
	}
	return &r, nil
}

// GetTasksForContextScoped returns all tasks for contextID owned by scope.
func (s *SQLiteStore) GetTasksForContextScoped(ctx context.Context, scope Scope, contextID string) ([]*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	all, err := s.GetTasksForContext(ctx, contextID)
	if err != nil {
		return nil, err
	}
	var filtered []*TaskRecord
	for _, t := range all {
		if scope.Matches(t.InstallationID, t.CloudID, t.UserAccountID) {
			filtered = append(filtered, t)
		}
	}
	return filtered, nil
}

// GetEventsScoped retrieves SSE events for taskID only if taskID belongs to scope.
func (s *SQLiteStore) GetEventsScoped(ctx context.Context, scope Scope, taskID string) ([]a2a.StreamResponse, error) {
	if _, err := s.GetTaskScoped(ctx, scope, taskID); err != nil {
		return nil, err
	}
	return s.GetEvents(ctx, taskID)
}

// ListTasksScoped retrieves all tasks owned by scope ordered newest-first by updated_at.
func (s *SQLiteStore) ListTasksScoped(ctx context.Context, scope Scope) ([]*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	query := `
	SELECT id, context_id, installation_id, cloud_id, user_account_id,
	       state, status_message, artifacts, metadata, created_at, updated_at
	FROM tasks
	WHERE installation_id = ? AND cloud_id = ? AND user_account_id = ?
	ORDER BY updated_at DESC;`

	rows, err := s.db.QueryContext(ctx, query, scope.InstallationID, scope.CloudID, scope.UserAccountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*TaskRecord
	for rows.Next() {
		var r TaskRecord
		var statusMsgJSON, artifactsJSON, metadataJSON, createdAtStr, updatedAtStr sql.NullString
		if err := rows.Scan(
			&r.ID, &r.ContextID, &r.InstallationID, &r.CloudID, &r.UserAccountID,
			&r.State, &statusMsgJSON, &artifactsJSON, &metadataJSON, &createdAtStr, &updatedAtStr,
		); err != nil {
			return nil, err
		}
		if statusMsgJSON.Valid && statusMsgJSON.String != "" {
			var msg a2a.Message
			if err := json.Unmarshal([]byte(statusMsgJSON.String), &msg); err == nil {
				r.StatusMessage = &msg
			}
		}
		if artifactsJSON.Valid && artifactsJSON.String != "" {
			_ = json.Unmarshal([]byte(artifactsJSON.String), &r.Artifacts)
		}
		if metadataJSON.Valid && metadataJSON.String != "" {
			_ = json.Unmarshal([]byte(metadataJSON.String), &r.Metadata)
		}
		if createdAtStr.Valid {
			r.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
		}
		if updatedAtStr.Valid {
			r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
		}
		results = append(results, &r)
	}
	return results, rows.Err()
}

// GetAuditLogScoped retrieves audit entries for taskID owned by scope.
func (s *SQLiteStore) GetAuditLogScoped(ctx context.Context, scope Scope, taskID string) ([]*AuditRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	if _, err := s.GetTaskScoped(ctx, scope, taskID); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	query := `
	SELECT id, installation_id, cloud_id, user_account_id, context_id,
	       task_id, event_type, actor_id, details, created_at
	FROM audit_logs
	WHERE task_id = ? AND installation_id = ? AND cloud_id = ? AND user_account_id = ?
	ORDER BY created_at ASC;`

	rows, err := s.db.QueryContext(ctx, query, taskID, scope.InstallationID, scope.CloudID, scope.UserAccountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*AuditRecord
	for rows.Next() {
		var a AuditRecord
		var detailsJSON, createdAtStr sql.NullString
		if err := rows.Scan(
			&a.ID, &a.InstallationID, &a.CloudID, &a.UserAccountID, &a.ContextID,
			&a.TaskID, &a.EventType, &a.ActorID, &detailsJSON, &createdAtStr,
		); err != nil {
			return nil, err
		}
		if detailsJSON.Valid && detailsJSON.String != "" {
			_ = json.Unmarshal([]byte(detailsJSON.String), &a.Details)
		}
		if createdAtStr.Valid {
			a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAtStr.String)
		}
		results = append(results, &a)
	}
	return results, rows.Err()
}

// UpsertInstallation persists or reactivates a site installation in SQLite.
// If the same cloudId had an older active installationId, it is deactivated (ADR-014).
func (s *SQLiteStore) UpsertInstallation(ctx context.Context, inst *InstallationRecord) error {
	now := time.Now().UTC()
	if inst.InstalledAt.IsZero() {
		inst.InstalledAt = now
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if inst.CloudID != "" {
		_, err = tx.ExecContext(ctx, `
			UPDATE installations
			SET active = 0, uninstalled_at = ?
			WHERE cloud_id = ? AND installation_id != ? AND active = 1`,
			now.Format(time.RFC3339Nano), inst.CloudID, inst.InstallationID,
		)
		if err != nil {
			return err
		}
	}

	activeInt := 0
	if inst.Active {
		activeInt = 1
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO installations (
			installation_id, cloud_id, api_base_url, environment_type, active, installed_at, uninstalled_at
		) VALUES (?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT(installation_id) DO UPDATE SET
			cloud_id = excluded.cloud_id,
			api_base_url = excluded.api_base_url,
			environment_type = excluded.environment_type,
			active = excluded.active,
			installed_at = excluded.installed_at,
			uninstalled_at = NULL`,
		inst.InstallationID, inst.CloudID, inst.ApiBaseUrl, inst.EnvironmentType, activeInt, inst.InstalledAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return err
	}

	return tx.Commit()
}

// GetInstallation retrieves an installation record by installationID from SQLite.
func (s *SQLiteStore) GetInstallation(ctx context.Context, installationID string) (*InstallationRecord, error) {
	var rec InstallationRecord
	var activeInt int
	var envType, installedAtStr, uninstalledAtStr sql.NullString

	err := s.db.QueryRowContext(ctx, `
		SELECT installation_id, cloud_id, api_base_url, environment_type, active, installed_at, uninstalled_at
		FROM installations WHERE installation_id = ?`, installationID,
	).Scan(
		&rec.InstallationID, &rec.CloudID, &rec.ApiBaseUrl, &envType, &activeInt, &installedAtStr, &uninstalledAtStr,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	rec.Active = activeInt == 1
	if envType.Valid {
		rec.EnvironmentType = envType.String
	}
	if installedAtStr.Valid {
		rec.InstalledAt, _ = time.Parse(time.RFC3339Nano, installedAtStr.String)
	}
	if uninstalledAtStr.Valid && uninstalledAtStr.String != "" {
		t, err := time.Parse(time.RFC3339Nano, uninstalledAtStr.String)
		if err == nil {
			rec.UninstalledAt = &t
		}
	}
	return &rec, nil
}

// MarkUninstalled marks an installation inactive in SQLite.
func (s *SQLiteStore) MarkUninstalled(ctx context.Context, installationID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
		UPDATE installations SET active = 0, uninstalled_at = ?
		WHERE installation_id = ?`, now, installationID)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil || rows == 0 {
		return ErrNotFound
	}
	return nil
}

// UpsertSampleScoped stores or updates the caller's sample incident record in SQLite.
func (s *SQLiteStore) UpsertSampleScoped(ctx context.Context, scope Scope, rec *SampleRecord) error {
	if !scope.IsValid() {
		return ErrTenantMismatch
	}
	now := time.Now().UTC()
	var resetAtStr string
	if !rec.ResetAt.IsZero() {
		resetAtStr = rec.ResetAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sample_incidents (
			installation_id, cloud_id, user_account_id, project_key, issue_key, issue_id,
			service, active_deployment, environment_state, reset_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)
		ON CONFLICT(installation_id, cloud_id, user_account_id) DO UPDATE SET
			project_key = excluded.project_key,
			issue_key = excluded.issue_key,
			issue_id = excluded.issue_id,
			service = excluded.service,
			active_deployment = excluded.active_deployment,
			environment_state = excluded.environment_state,
			reset_at = excluded.reset_at,
			updated_at = excluded.updated_at`,
		scope.InstallationID, scope.CloudID, scope.UserAccountID,
		rec.ProjectKey, rec.IssueKey, rec.IssueID,
		rec.Service, rec.ActiveDeployment, rec.EnvironmentState,
		resetAtStr, now.Format(time.RFC3339Nano),
	)
	return err
}

// GetSampleScoped returns the caller's persisted sample incident record from SQLite.
func (s *SQLiteStore) GetSampleScoped(ctx context.Context, scope Scope) (*SampleRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	var rec SampleRecord
	var issueID, resetAtStr, updatedAtStr sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT installation_id, cloud_id, user_account_id, project_key, issue_key, issue_id,
		       service, active_deployment, environment_state, reset_at, updated_at
		FROM sample_incidents
		WHERE installation_id = ? AND cloud_id = ? AND user_account_id = ?`,
		scope.InstallationID, scope.CloudID, scope.UserAccountID,
	).Scan(
		&rec.InstallationID, &rec.CloudID, &rec.UserAccountID,
		&rec.ProjectKey, &rec.IssueKey, &issueID,
		&rec.Service, &rec.ActiveDeployment, &rec.EnvironmentState,
		&resetAtStr, &updatedAtStr,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if issueID.Valid {
		rec.IssueID = issueID.String
	}
	if resetAtStr.Valid && resetAtStr.String != "" {
		rec.ResetAt, _ = time.Parse(time.RFC3339Nano, resetAtStr.String)
	}
	if updatedAtStr.Valid {
		rec.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAtStr.String)
	}
	return &rec, nil
}

// Ping verifies the underlying SQLite connection is open and responsive.
func (s *SQLiteStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Close closes the underlying SQLite database connection.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}
