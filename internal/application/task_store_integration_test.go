package application

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	plainchunker "github.com/dengzii/hound/internal/adapter/chunker/plain"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	tasksqlite "github.com/dengzii/hound/internal/adapter/task/sqlite"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestIngestionQueuePersistsTaskHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	store, err := tasksqlite.New(tasksqlite.Config{Path: path})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 2,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: preprocessorsmart.New(preprocessorsmart.Config{}),
		Chunker:      plainchunker.New(plainchunker.Config{DefaultSize: 5, DefaultOverlap: 1}),
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  &ingestionVectorStoreStub{},
		TaskStore:    store,
	})
	taskResult, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{Title: "Persisted", Content: "persist this task"}},
	})
	if err != nil {
		t.Fatalf("enqueue ingestion task: %v", err)
	}
	waitForIngestionTask(t, service, taskResult.Task.ID, domain.IngestionTaskCompleted)
	if err := service.Close(context.Background()); err != nil {
		t.Fatalf("close service: %v", err)
	}

	reopened, err := tasksqlite.New(tasksqlite.Config{Path: path})
	if err != nil {
		t.Fatalf("reopen task store: %v", err)
	}
	defer reopened.Close()
	tasks, total, err := reopened.List(context.Background(), ports.IngestionTaskListQuery{Limit: 10})
	if err != nil {
		t.Fatalf("list persisted tasks: %v", err)
	}
	if total != 1 || len(tasks) != 1 || tasks[0].ID != taskResult.Task.ID || tasks[0].Status != domain.IngestionTaskCompleted {
		t.Fatalf("unexpected persisted task history: total=%d tasks=%#v", total, tasks)
	}
}

func TestIngestionQueueRecoversPersistedJob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	store, err := tasksqlite.New(tasksqlite.Config{Path: path})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	document := domain.Document{ID: "doc-recovered", Title: "Recovered", Content: "recover this document"}
	prepared, err := prepareChunkedDocument("documents", document, []domain.Chunk{{Content: document.Content, Start: 0, End: len(document.Content)}})
	if err != nil {
		t.Fatalf("prepare recovery document: %v", err)
	}
	job := ingestionJob{TaskID: "task-recovered", Collection: "documents", Documents: []preparedIngestionDocument{prepared}}
	payload, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("encode recovery job: %v", err)
	}
	startedAt := time.Now().UTC().Add(-time.Minute)
	task := domain.IngestionTask{
		ID: "task-recovered", Status: domain.IngestionTaskRunning, Collection: "documents",
		DocumentCount: 1, DocumentIDs: []string{document.ID}, DocumentTitles: []string{document.Title},
		CreatedAt: startedAt.Add(-time.Minute), StartedAt: &startedAt,
	}
	if err := store.Create(context.Background(), task, payload); err != nil {
		t.Fatalf("persist interrupted task: %v", err)
	}

	vectorStore := &ingestionVectorStoreStub{}
	service := NewService(Dependencies{
		Options:      Options{DefaultCollection: "documents", IngestionQueueSize: 2, IngestionWorkers: 1, IngestionTaskLimit: 10},
		Preprocessor: preprocessorsmart.New(preprocessorsmart.Config{}),
		Chunker:      plainchunker.New(plainchunker.Config{DefaultSize: 20}),
		Embedder:     ingestionEmbedderStub{}, VectorStore: vectorStore, TaskStore: store,
	})
	recovered, err := service.RecoverIngestionTasks(context.Background())
	if err != nil {
		t.Fatalf("recover tasks: %v", err)
	}
	if recovered != 1 {
		t.Fatalf("unexpected recovered task count: %d", recovered)
	}
	completed := waitForIngestionTask(t, service, task.ID, domain.IngestionTaskCompleted)
	if completed.ProcessedDocuments != 1 || completed.StartedAt == nil || completed.FinishedAt == nil {
		t.Fatalf("unexpected recovered task: %#v", completed)
	}
	records, _ := vectorStore.snapshot()
	if len(recordsOfKind(records, ports.VectorRecordChild)) != 1 {
		t.Fatalf("recovered job did not write child record: %#v", records)
	}
	closeIngestionTestService(t, service)
}

func TestIngestionQueueQuarantinesLegacyTaskWithoutPayload(t *testing.T) {
	store, err := tasksqlite.New(tasksqlite.Config{Path: filepath.Join(t.TempDir(), "tasks.db")})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	task := domain.IngestionTask{
		ID: "task-legacy", Status: domain.IngestionTaskQueued, Collection: "documents",
		DocumentCount: 1, DocumentIDs: []string{"doc-legacy"}, CreatedAt: time.Now().UTC(),
	}
	if err := store.Create(context.Background(), task, nil); err != nil {
		t.Fatalf("persist legacy task: %v", err)
	}
	service := NewService(Dependencies{
		Options:   Options{IngestionQueueSize: 2, IngestionWorkers: 1, IngestionTaskLimit: 10},
		TaskStore: store,
	})
	recovered, err := service.RecoverIngestionTasks(context.Background())
	if err != nil {
		t.Fatalf("quarantine legacy task: %v", err)
	}
	if recovered != 0 {
		t.Fatalf("unexpected recovered legacy task count: %d", recovered)
	}
	result, err := service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{Status: domain.IngestionTaskFailed, Limit: 10})
	if err != nil {
		t.Fatalf("list quarantined task: %v", err)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].ID != task.ID || result.Tasks[0].Error == "" {
		t.Fatalf("legacy task was not quarantined: %#v", result.Tasks)
	}
	closeIngestionTestService(t, service)
}

func TestIngestionQueuePreservesInterruptedTaskForRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	store, err := tasksqlite.New(tasksqlite.Config{Path: path})
	if err != nil {
		t.Fatalf("open task store: %v", err)
	}
	started := make(chan struct{})
	embedder := &blockingIngestionEmbedder{started: started, release: make(chan struct{})}
	service := NewService(Dependencies{
		Options:      Options{DefaultCollection: "documents", IngestionQueueSize: 2, IngestionWorkers: 1, IngestionTaskLimit: 10},
		Preprocessor: preprocessorsmart.New(preprocessorsmart.Config{}),
		Chunker:      plainchunker.New(plainchunker.Config{DefaultSize: 20}),
		Embedder:     embedder, VectorStore: &ingestionVectorStoreStub{}, TaskStore: store,
	})
	accepted, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{ID: "doc-interrupted", Content: "interrupted ingestion"}},
	})
	if err != nil {
		t.Fatalf("enqueue task: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not start")
	}
	closeIngestionTestService(t, service)

	reopened, err := tasksqlite.New(tasksqlite.Config{Path: path})
	if err != nil {
		t.Fatalf("reopen task store: %v", err)
	}
	defer reopened.Close()
	incomplete, err := reopened.ListIncomplete(context.Background())
	if err != nil {
		t.Fatalf("list interrupted task: %v", err)
	}
	if len(incomplete) != 1 || incomplete[0].Task.ID != accepted.Task.ID || incomplete[0].Task.Status != domain.IngestionTaskQueued || len(incomplete[0].Payload) == 0 {
		t.Fatalf("interrupted task was not preserved: %#v", incomplete)
	}
}
