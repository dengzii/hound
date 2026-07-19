package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const timeFormat = time.RFC3339Nano

type Config struct {
	Path string
}

type Store struct {
	db *sql.DB
}

var _ ports.IngestionTaskStore = (*Store)(nil)

func New(configValue Config) (*Store, error) {
	path := strings.TrimSpace(configValue.Path)
	if path == "" {
		return nil, fmt.Errorf("sqlite task store path is required")
	}
	if !strings.HasPrefix(path, "file:") && path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite task store directory: %w", err)
		}
	}
	database, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite task store: %w", err)
	}
	database.SetMaxOpenConns(1)
	store := &Store{db: database}
	if err := store.prepare(context.Background()); err != nil {
		_ = database.Close()
		return nil, err
	}
	return store, nil
}

func (store *Store) prepare(ctx context.Context) error {
	statements := []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
		"PRAGMA busy_timeout = 5000",
		`CREATE TABLE IF NOT EXISTS ingestion_tasks (
			id TEXT PRIMARY KEY,
			status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'failed')),
			collection TEXT NOT NULL,
			document_count INTEGER NOT NULL,
			processed_documents INTEGER NOT NULL,
			created_summaries INTEGER NOT NULL,
			created_parents INTEGER NOT NULL,
			created_chunks INTEGER NOT NULL,
			document_ids_json TEXT NOT NULL,
			document_titles_json TEXT NOT NULL,
			error TEXT NOT NULL,
			created_at TEXT NOT NULL,
			started_at TEXT,
			finished_at TEXT,
			payload_json TEXT NOT NULL DEFAULT ''
		)`,
		"CREATE INDEX IF NOT EXISTS ingestion_tasks_status_created_idx ON ingestion_tasks(status, created_at DESC)",
		"CREATE INDEX IF NOT EXISTS ingestion_tasks_created_idx ON ingestion_tasks(created_at DESC)",
	}
	for _, statement := range statements {
		if _, err := store.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("prepare sqlite task store: %w", err)
		}
	}
	if err := store.ensurePayloadColumn(ctx); err != nil {
		return err
	}
	if err := store.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping sqlite task store: %w", err)
	}
	return nil
}

func (store *Store) ensurePayloadColumn(ctx context.Context) error {
	rows, err := store.db.QueryContext(ctx, "PRAGMA table_info(ingestion_tasks)")
	if err != nil {
		return fmt.Errorf("inspect sqlite ingestion task schema: %w", err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var sequence int
		var name, columnType string
		var notNull int
		var defaultValue any
		var primaryKey int
		if err := rows.Scan(&sequence, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return fmt.Errorf("scan sqlite ingestion task schema: %w", err)
		}
		found = found || name == "payload_json"
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate sqlite ingestion task schema: %w", err)
	}
	if found {
		return nil
	}
	if _, err := store.db.ExecContext(ctx, "ALTER TABLE ingestion_tasks ADD COLUMN payload_json TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("add sqlite ingestion task payload: %w", err)
	}
	return nil
}

func (store *Store) Create(ctx context.Context, task domain.IngestionTask, payload []byte) error {
	record, err := encodeTask(task)
	if err != nil {
		return err
	}
	_, err = store.db.ExecContext(ctx, `INSERT INTO ingestion_tasks (
		id, status, collection, document_count, processed_documents, created_summaries,
		created_parents, created_chunks, document_ids_json, document_titles_json, error,
		created_at, started_at, finished_at, payload_json
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, append(record.values(), string(payload))...)
	if err != nil {
		return fmt.Errorf("create ingestion task %q: %w", task.ID, err)
	}
	return nil
}

func (store *Store) ListIncomplete(ctx context.Context) ([]ports.RecoverableIngestionTask, error) {
	rows, err := store.db.QueryContext(ctx, `SELECT
		id, status, collection, document_count, processed_documents, created_summaries,
		created_parents, created_chunks, document_ids_json, document_titles_json, error,
		created_at, started_at, finished_at, payload_json
		FROM ingestion_tasks WHERE status IN ('queued', 'running') ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete sqlite ingestion tasks: %w", err)
	}
	defer rows.Close()
	result := make([]ports.RecoverableIngestionTask, 0)
	for rows.Next() {
		var payload string
		task, err := scanTaskWithPayload(rows, &payload)
		if err != nil {
			return nil, err
		}
		result = append(result, ports.RecoverableIngestionTask{Task: task, Payload: []byte(payload)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incomplete sqlite ingestion tasks: %w", err)
	}
	return result, nil
}

func (store *Store) Update(ctx context.Context, task domain.IngestionTask) error {
	record, err := encodeTask(task)
	if err != nil {
		return err
	}
	result, err := store.db.ExecContext(ctx, `UPDATE ingestion_tasks SET
		status = ?, collection = ?, document_count = ?, processed_documents = ?,
		created_summaries = ?, created_parents = ?, created_chunks = ?,
		document_ids_json = ?, document_titles_json = ?, error = ?, created_at = ?,
		started_at = ?, finished_at = ?
	WHERE id = ?`,
		record.Status, record.Collection, record.DocumentCount, record.ProcessedDocuments,
		record.CreatedSummaries, record.CreatedParents, record.CreatedChunks,
		record.DocumentIDsJSON, record.DocumentTitlesJSON, record.Error, record.CreatedAt,
		record.StartedAt, record.FinishedAt, record.ID,
	)
	if err != nil {
		return fmt.Errorf("update ingestion task %q: %w", task.ID, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect ingestion task %q update: %w", task.ID, err)
	}
	if rows != 1 {
		return fmt.Errorf("update ingestion task %q: task does not exist", task.ID)
	}
	return nil
}

func (store *Store) Delete(ctx context.Context, taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return fmt.Errorf("delete ingestion task ID is required")
	}
	if _, err := store.db.ExecContext(ctx, "DELETE FROM ingestion_tasks WHERE id = ?", taskID); err != nil {
		return fmt.Errorf("delete ingestion task %q: %w", taskID, err)
	}
	return nil
}

func (store *Store) List(ctx context.Context, query ports.IngestionTaskListQuery) ([]domain.IngestionTask, int, error) {
	if query.Limit <= 0 {
		return nil, 0, fmt.Errorf("sqlite task list limit must be greater than zero")
	}
	transaction, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, fmt.Errorf("begin sqlite task list: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()

	where := ""
	arguments := make([]any, 0, 2)
	if query.Status != "" {
		where = " WHERE status = ?"
		arguments = append(arguments, query.Status)
	}
	var total int
	if err := transaction.QueryRowContext(ctx, "SELECT COUNT(*) FROM ingestion_tasks"+where, arguments...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count sqlite ingestion tasks: %w", err)
	}
	rows, err := transaction.QueryContext(ctx, `SELECT
		id, status, collection, document_count, processed_documents, created_summaries,
		created_parents, created_chunks, document_ids_json, document_titles_json, error,
		created_at, started_at, finished_at
		FROM ingestion_tasks`+where+" ORDER BY created_at DESC, id DESC LIMIT ?", append(arguments, query.Limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list sqlite ingestion tasks: %w", err)
	}
	defer rows.Close()
	tasks := make([]domain.IngestionTask, 0, min(query.Limit, total))
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate sqlite ingestion tasks: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, fmt.Errorf("close sqlite ingestion task rows: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		return nil, 0, fmt.Errorf("commit sqlite task list: %w", err)
	}
	return tasks, total, nil
}

func (store *Store) Counts(ctx context.Context) (ports.IngestionTaskCounts, error) {
	rows, err := store.db.QueryContext(ctx, "SELECT status, COUNT(*) FROM ingestion_tasks GROUP BY status")
	if err != nil {
		return ports.IngestionTaskCounts{}, fmt.Errorf("count sqlite ingestion task statuses: %w", err)
	}
	defer rows.Close()
	var counts ports.IngestionTaskCounts
	for rows.Next() {
		var status domain.IngestionTaskStatus
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return ports.IngestionTaskCounts{}, fmt.Errorf("scan sqlite ingestion task count: %w", err)
		}
		switch status {
		case domain.IngestionTaskQueued:
			counts.Queued = count
		case domain.IngestionTaskRunning:
			counts.Running = count
		case domain.IngestionTaskCompleted:
			counts.Completed = count
		case domain.IngestionTaskFailed:
			counts.Failed = count
		}
	}
	if err := rows.Err(); err != nil {
		return ports.IngestionTaskCounts{}, fmt.Errorf("iterate sqlite ingestion task counts: %w", err)
	}
	return counts, nil
}

func (store *Store) Trim(ctx context.Context, historyLimit int) error {
	if historyLimit <= 0 {
		return fmt.Errorf("sqlite task history limit must be greater than zero")
	}
	_, err := store.db.ExecContext(ctx, `DELETE FROM ingestion_tasks WHERE id IN (
		SELECT id FROM ingestion_tasks
		WHERE status IN ('completed', 'failed')
		ORDER BY created_at DESC, id DESC
		LIMIT -1 OFFSET ?
	)`, historyLimit)
	if err != nil {
		return fmt.Errorf("trim sqlite ingestion task history: %w", err)
	}
	return nil
}

func (store *Store) Close() error {
	return store.db.Close()
}

type taskRecord struct {
	ID                 string
	Status             string
	Collection         string
	DocumentCount      int
	ProcessedDocuments int
	CreatedSummaries   int
	CreatedParents     int
	CreatedChunks      int
	DocumentIDsJSON    string
	DocumentTitlesJSON string
	Error              string
	CreatedAt          string
	StartedAt          any
	FinishedAt         any
}

func encodeTask(task domain.IngestionTask) (taskRecord, error) {
	if strings.TrimSpace(task.ID) == "" {
		return taskRecord{}, fmt.Errorf("ingestion task ID is required")
	}
	if err := validateTaskStatus(task.Status); err != nil {
		return taskRecord{}, err
	}
	documentIDs, err := json.Marshal(task.DocumentIDs)
	if err != nil {
		return taskRecord{}, fmt.Errorf("encode ingestion task %q document IDs: %w", task.ID, err)
	}
	documentTitles, err := json.Marshal(task.DocumentTitles)
	if err != nil {
		return taskRecord{}, fmt.Errorf("encode ingestion task %q document titles: %w", task.ID, err)
	}
	return taskRecord{
		ID:                 task.ID,
		Status:             string(task.Status),
		Collection:         task.Collection,
		DocumentCount:      task.DocumentCount,
		ProcessedDocuments: task.ProcessedDocuments,
		CreatedSummaries:   task.CreatedSummaries,
		CreatedParents:     task.CreatedParents,
		CreatedChunks:      task.CreatedChunks,
		DocumentIDsJSON:    string(documentIDs),
		DocumentTitlesJSON: string(documentTitles),
		Error:              task.Error,
		CreatedAt:          task.CreatedAt.UTC().Format(timeFormat),
		StartedAt:          nullableTime(task.StartedAt),
		FinishedAt:         nullableTime(task.FinishedAt),
	}, nil
}

func (record taskRecord) values() []any {
	return []any{
		record.ID, record.Status, record.Collection, record.DocumentCount, record.ProcessedDocuments,
		record.CreatedSummaries, record.CreatedParents, record.CreatedChunks, record.DocumentIDsJSON,
		record.DocumentTitlesJSON, record.Error, record.CreatedAt, record.StartedAt, record.FinishedAt,
	}
}

type rowScanner interface {
	Scan(...any) error
}

func scanTask(scanner rowScanner) (domain.IngestionTask, error) {
	var record taskRecord
	var startedAt sql.NullString
	var finishedAt sql.NullString
	if err := scanner.Scan(
		&record.ID, &record.Status, &record.Collection, &record.DocumentCount, &record.ProcessedDocuments,
		&record.CreatedSummaries, &record.CreatedParents, &record.CreatedChunks, &record.DocumentIDsJSON,
		&record.DocumentTitlesJSON, &record.Error, &record.CreatedAt, &startedAt, &finishedAt,
	); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("scan sqlite ingestion task: %w", err)
	}
	return decodeTaskRecord(record, startedAt, finishedAt)
}

func decodeTaskRecord(record taskRecord, startedAt, finishedAt sql.NullString) (domain.IngestionTask, error) {
	createdAt, err := parseTime(record.CreatedAt)
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q created_at: %w", record.ID, err)
	}
	task := domain.IngestionTask{
		ID:                 record.ID,
		Status:             domain.IngestionTaskStatus(record.Status),
		Collection:         record.Collection,
		DocumentCount:      record.DocumentCount,
		ProcessedDocuments: record.ProcessedDocuments,
		CreatedSummaries:   record.CreatedSummaries,
		CreatedParents:     record.CreatedParents,
		CreatedChunks:      record.CreatedChunks,
		Error:              record.Error,
		CreatedAt:          createdAt,
	}
	if err := validateTaskStatus(task.Status); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q: %w", record.ID, err)
	}
	if err := json.Unmarshal([]byte(record.DocumentIDsJSON), &task.DocumentIDs); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q document IDs: %w", record.ID, err)
	}
	if err := json.Unmarshal([]byte(record.DocumentTitlesJSON), &task.DocumentTitles); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q document titles: %w", record.ID, err)
	}
	if startedAt.Valid {
		value, err := parseTime(startedAt.String)
		if err != nil {
			return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q started_at: %w", record.ID, err)
		}
		task.StartedAt = &value
	}
	if finishedAt.Valid {
		value, err := parseTime(finishedAt.String)
		if err != nil {
			return domain.IngestionTask{}, fmt.Errorf("decode ingestion task %q finished_at: %w", record.ID, err)
		}
		task.FinishedAt = &value
	}
	return task, nil
}

func scanTaskWithPayload(scanner rowScanner, payload *string) (domain.IngestionTask, error) {
	var record taskRecord
	var startedAt sql.NullString
	var finishedAt sql.NullString
	if err := scanner.Scan(
		&record.ID, &record.Status, &record.Collection, &record.DocumentCount, &record.ProcessedDocuments,
		&record.CreatedSummaries, &record.CreatedParents, &record.CreatedChunks, &record.DocumentIDsJSON,
		&record.DocumentTitlesJSON, &record.Error, &record.CreatedAt, &startedAt, &finishedAt, payload,
	); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("scan sqlite recoverable ingestion task: %w", err)
	}
	return decodeTaskRecord(record, startedAt, finishedAt)
}

func validateTaskStatus(status domain.IngestionTaskStatus) error {
	switch status {
	case domain.IngestionTaskQueued, domain.IngestionTaskRunning, domain.IngestionTaskCompleted, domain.IngestionTaskFailed:
		return nil
	default:
		return fmt.Errorf("unsupported ingestion task status %q", status)
	}
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(timeFormat)
}

func parseTime(value string) (time.Time, error) {
	parsed, err := time.Parse(timeFormat, value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}
