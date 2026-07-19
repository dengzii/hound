package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestStorePersistsTaskLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	store, err := New(Config{Path: path})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	createdAt := time.Date(2026, time.July, 16, 1, 2, 3, 0, time.UTC)
	task := domain.IngestionTask{
		ID:             "task-1",
		Status:         domain.IngestionTaskQueued,
		Collection:     "documents",
		DocumentCount:  2,
		DocumentIDs:    []string{"doc-1", "doc-2"},
		DocumentTitles: []string{"One", "Two"},
		CreatedAt:      createdAt,
	}
	if err := store.Create(context.Background(), task, []byte(`{"task_id":"task-1"}`)); err != nil {
		t.Fatalf("create task: %v", err)
	}
	startedAt := createdAt.Add(time.Second)
	finishedAt := createdAt.Add(2 * time.Second)
	task.Status = domain.IngestionTaskCompleted
	task.ProcessedDocuments = 2
	task.CreatedParents = 3
	task.CreatedChunks = 5
	task.StartedAt = &startedAt
	task.FinishedAt = &finishedAt
	if err := store.Update(context.Background(), task); err != nil {
		t.Fatalf("update task: %v", err)
	}

	tasks, total, err := store.List(context.Background(), ports.IngestionTaskListQuery{Limit: 10})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if total != 1 || len(tasks) != 1 {
		t.Fatalf("unexpected task list total=%d tasks=%#v", total, tasks)
	}
	stored := tasks[0]
	if stored.ID != task.ID || stored.Status != domain.IngestionTaskCompleted || stored.ProcessedDocuments != 2 || stored.CreatedChunks != 5 {
		t.Fatalf("unexpected stored task: %#v", stored)
	}
	if stored.StartedAt == nil || !stored.StartedAt.Equal(startedAt) || stored.FinishedAt == nil || !stored.FinishedAt.Equal(finishedAt) {
		t.Fatalf("unexpected stored timestamps: %#v", stored)
	}
	counts, err := store.Counts(context.Background())
	if err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if counts.Completed != 1 || counts.Queued != 0 {
		t.Fatalf("unexpected task counts: %#v", counts)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close task store: %v", err)
	}

	reopened, err := New(Config{Path: path})
	if err != nil {
		t.Fatalf("reopen task store: %v", err)
	}
	defer reopened.Close()
	tasks, total, err = reopened.List(context.Background(), ports.IngestionTaskListQuery{
		Status: domain.IngestionTaskCompleted,
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("list reopened tasks: %v", err)
	}
	if total != 1 || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("unexpected reopened tasks: total=%d tasks=%#v", total, tasks)
	}
}

func TestStoreListsIncompleteTasksAndTrimsTerminalHistory(t *testing.T) {
	store, err := New(Config{Path: filepath.Join(t.TempDir(), "tasks.db")})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	defer store.Close()
	baseTime := time.Date(2026, time.July, 16, 0, 0, 0, 0, time.UTC)
	statuses := []domain.IngestionTaskStatus{
		domain.IngestionTaskCompleted,
		domain.IngestionTaskCompleted,
		domain.IngestionTaskCompleted,
		domain.IngestionTaskRunning,
	}
	for index, status := range statuses {
		task := domain.IngestionTask{
			ID:            "task-" + string(rune('a'+index)),
			Status:        status,
			Collection:    "documents",
			DocumentCount: 1,
			CreatedAt:     baseTime.Add(time.Duration(index) * time.Minute),
		}
		if err := store.Create(context.Background(), task, []byte("payload-"+task.ID)); err != nil {
			t.Fatalf("create task %d: %v", index, err)
		}
	}
	if err := store.Trim(context.Background(), 2); err != nil {
		t.Fatalf("trim tasks: %v", err)
	}
	tasks, total, err := store.List(context.Background(), ports.IngestionTaskListQuery{Limit: 10})
	if err != nil {
		t.Fatalf("list trimmed tasks: %v", err)
	}
	if total != 3 || len(tasks) != 3 {
		t.Fatalf("unexpected trimmed tasks: total=%d tasks=%#v", total, tasks)
	}
	recoverable, err := store.ListIncomplete(context.Background())
	if err != nil {
		t.Fatalf("list incomplete tasks: %v", err)
	}
	if len(recoverable) != 1 || recoverable[0].Task.ID != "task-d" || string(recoverable[0].Payload) != "payload-task-d" {
		t.Fatalf("unexpected recoverable tasks: %#v", recoverable)
	}
}
