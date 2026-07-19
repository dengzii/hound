package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
)

func TestImporterSubmitsBoundedBatches(t *testing.T) {
	parquetPath := filepath.Join(t.TempDir(), "train_part_000.parquet")
	rows := []wikipediaRow{
		wikipediaTestRow("13", "https://zh.wikipedia.org/wiki/数学", "数学", "数学正文"),
		wikipediaTestRow("14", "https://zh.wikipedia.org/wiki/物理学", "物理学", "物理正文"),
		wikipediaTestRow("15", "https://zh.wikipedia.org/wiki/化学", "化学", "化学正文"),
		wikipediaTestRow("16", "https://zh.wikipedia.org/wiki/空", "空", ""),
	}
	if err := parquet.WriteFile(parquetPath, rows); err != nil {
		t.Fatalf("write test parquet: %v", err)
	}

	datasetServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/train_part_000.parquet" {
			http.NotFound(response, request)
			return
		}
		http.ServeFile(response, request, parquetPath)
	}))
	defer datasetServer.Close()

	var mutex sync.Mutex
	requests := make([]application.IngestDocumentsRequest, 0, 2)
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/documents" {
			http.NotFound(response, request)
			return
		}
		var input application.IngestDocumentsRequest
		if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
			t.Fatalf("decode ingestion request: %v", err)
		}
		mutex.Lock()
		requests = append(requests, input)
		taskID := "task-" + string(rune('1'+len(requests)-1))
		mutex.Unlock()
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(response).Encode(application.IngestDocumentsResult{Task: domain.IngestionTask{
			ID:     taskID,
			Status: domain.IngestionTaskQueued,
		}})
	}))
	defer serviceServer.Close()

	config := testImportConfig(datasetServer.URL, serviceServer.URL)
	config.MaxDocuments = 3
	config.BatchSize = 2
	config.WaitForTasks = false
	var output bytes.Buffer
	if err := newImporter(config, &output).Run(context.Background()); err != nil {
		t.Fatalf("run importer: %v", err)
	}

	mutex.Lock()
	defer mutex.Unlock()
	if len(requests) != 2 || len(requests[0].Documents) != 2 || len(requests[1].Documents) != 1 {
		t.Fatalf("unexpected batches: %#v", requests)
	}
	first := requests[0].Documents[0]
	if first.ID != "wikipedia-zh-13" || first.Title != "数学" || first.Content != "数学正文" || first.URI != "https://zh.wikipedia.org/wiki/数学" {
		t.Fatalf("unexpected first document: %#v", first)
	}
	if first.Metadata["content_type"] != "encyclopedia" || first.Metadata["dataset"] != datasetName || first.Metadata["language"] != "zh" {
		t.Fatalf("unexpected metadata: %#v", first.Metadata)
	}
	if requests[0].DocumentType != application.IngestionDocumentTypeWikipedia || requests[0].Collection != "" || requests[0].Preprocessing.Strategy != "" {
		t.Fatalf("unexpected ingestion options: %#v", requests[0])
	}
	if !bytes.Contains(output.Bytes(), []byte("selected=3")) || !bytes.Contains(output.Bytes(), []byte("batches=2")) {
		t.Fatalf("unexpected output: %s", output.String())
	}
}

func TestImporterReadsLocalParquetDirectory(t *testing.T) {
	datasetDirectory := t.TempDir()
	parquetPath := filepath.Join(datasetDirectory, "train_part_000.parquet")
	rows := []wikipediaRow{
		wikipediaTestRow("13", "https://zh.wikipedia.org/wiki/数学", "数学", "数学正文"),
	}
	if err := parquet.WriteFile(parquetPath, rows); err != nil {
		t.Fatalf("write test parquet: %v", err)
	}

	config := testImportConfig("not-a-url", "")
	config.DatasetDir = datasetDirectory
	config.DryRun = true
	config.MaxDocuments = 1
	var output bytes.Buffer
	if err := config.Validate(); err != nil {
		t.Fatalf("validate local importer config: %v", err)
	}
	if err := newImporter(config, &output).Run(context.Background()); err != nil {
		t.Fatalf("run local importer: %v", err)
	}
	if !bytes.Contains(output.Bytes(), []byte("opened local part=train_part_000.parquet")) || !bytes.Contains(output.Bytes(), []byte("selected=1")) {
		t.Fatalf("unexpected output: %s", output.String())
	}
	if _, err := os.Stat(parquetPath); err != nil {
		t.Fatalf("local parquet file should be preserved: %v", err)
	}
}

func TestImporterWaitsForCompletedTask(t *testing.T) {
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/tasks" {
			http.NotFound(response, request)
			return
		}
		_ = json.NewEncoder(response).Encode(application.ListIngestionTasksResult{Tasks: []domain.IngestionTask{{
			ID:     "task-ready",
			Status: domain.IngestionTaskCompleted,
		}}})
	}))
	defer serviceServer.Close()

	config := testImportConfig("http://example.test", serviceServer.URL)
	config.PollInterval = time.Millisecond
	config.TaskTimeout = time.Second
	importer := newImporter(config, &bytes.Buffer{})
	if err := importer.waitForTask(context.Background(), "task-ready"); err != nil {
		t.Fatalf("wait for task: %v", err)
	}
}

func TestImporterSubmitsBatchesConcurrently(t *testing.T) {
	parquetPath := filepath.Join(t.TempDir(), "train_part_000.parquet")
	rows := []wikipediaRow{
		wikipediaTestRow("21", "https://zh.wikipedia.org/wiki/一", "一", "正文一"),
		wikipediaTestRow("22", "https://zh.wikipedia.org/wiki/二", "二", "正文二"),
		wikipediaTestRow("23", "https://zh.wikipedia.org/wiki/三", "三", "正文三"),
		wikipediaTestRow("24", "https://zh.wikipedia.org/wiki/四", "四", "正文四"),
	}
	if err := parquet.WriteFile(parquetPath, rows); err != nil {
		t.Fatalf("write test parquet: %v", err)
	}

	datasetServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/train_part_000.parquet" {
			http.NotFound(response, request)
			return
		}
		http.ServeFile(response, request, parquetPath)
	}))
	defer datasetServer.Close()

	var submitted atomic.Int32
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/documents":
			taskNumber := submitted.Add(1)
			response.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(response).Encode(application.IngestDocumentsResult{Task: domain.IngestionTask{
				ID:     fmt.Sprintf("task-%d", taskNumber),
				Status: domain.IngestionTaskQueued,
			}})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/tasks":
			status := domain.IngestionTaskRunning
			if submitted.Load() >= 2 {
				status = domain.IngestionTaskCompleted
			}
			_ = json.NewEncoder(response).Encode(application.ListIngestionTasksResult{Tasks: []domain.IngestionTask{
				{ID: "task-1", Status: status},
				{ID: "task-2", Status: status},
			}})
		default:
			http.NotFound(response, request)
		}
	}))
	defer serviceServer.Close()

	config := testImportConfig(datasetServer.URL, serviceServer.URL)
	config.MaxDocuments = 4
	config.BatchSize = 2
	config.Concurrency = 2
	config.WaitForTasks = true
	config.TaskTimeout = time.Second
	if err := newImporter(config, &bytes.Buffer{}).Run(context.Background()); err != nil {
		t.Fatalf("run importer: %v", err)
	}
	if submitted.Load() != 2 {
		t.Fatalf("expected two submitted batches, got %d", submitted.Load())
	}
}

func TestBatchDispatcherRetriesFailedTask(t *testing.T) {
	var submitted atomic.Int32
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/documents":
			taskNumber := submitted.Add(1)
			response.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(response).Encode(application.IngestDocumentsResult{Task: domain.IngestionTask{
				ID:     fmt.Sprintf("task-%d", taskNumber),
				Status: domain.IngestionTaskQueued,
			}})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/tasks":
			_ = json.NewEncoder(response).Encode(application.ListIngestionTasksResult{Tasks: []domain.IngestionTask{
				{ID: "task-1", Status: domain.IngestionTaskFailed, Error: "embedding provider overloaded"},
				{ID: "task-2", Status: domain.IngestionTaskCompleted},
			}})
		default:
			http.NotFound(response, request)
		}
	}))
	defer serviceServer.Close()

	config := testImportConfig("http://example.test", serviceServer.URL)
	config.WaitForTasks = true
	config.MaxAttempts = 2
	config.RetryBackoff = time.Millisecond
	var output bytes.Buffer
	importer := newImporter(config, &output)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dispatcher := &batchDispatcher{
		importer:       importer,
		ctx:            ctx,
		startedAt:      time.Now(),
		totalDocuments: 1,
	}
	job := batchJob{Number: 1, Documents: []domain.Document{{ID: "document-1", Content: "content"}}}
	if err := dispatcher.process(job); err != nil {
		t.Fatalf("process retried batch: %v", err)
	}
	if submitted.Load() != 2 {
		t.Fatalf("expected two attempts, got %d", submitted.Load())
	}
	if !bytes.Contains(output.Bytes(), []byte("retrying batch=1")) || !bytes.Contains(output.Bytes(), []byte("progress documents=1/1")) {
		t.Fatalf("unexpected retry output: %s", output.String())
	}
}

func TestBatchDispatcherDoesNotResubmitTaskStillRunningAtTimeout(t *testing.T) {
	var submitted atomic.Int32
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/documents":
			submitted.Add(1)
			response.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(response).Encode(application.IngestDocumentsResult{Task: domain.IngestionTask{
				ID:     "task-running",
				Status: domain.IngestionTaskQueued,
			}})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/tasks":
			_ = json.NewEncoder(response).Encode(application.ListIngestionTasksResult{Tasks: []domain.IngestionTask{{
				ID:     "task-running",
				Status: domain.IngestionTaskRunning,
			}}})
		default:
			http.NotFound(response, request)
		}
	}))
	defer serviceServer.Close()

	config := testImportConfig("http://example.test", serviceServer.URL)
	config.WaitForTasks = true
	config.MaxAttempts = 3
	config.TaskTimeout = 20 * time.Millisecond
	config.PollInterval = time.Millisecond
	var output bytes.Buffer
	importer := newImporter(config, &output)
	dispatcher := &batchDispatcher{
		importer:       importer,
		ctx:            context.Background(),
		startedAt:      time.Now(),
		totalDocuments: 1,
	}
	err := dispatcher.process(batchJob{Number: 1, Documents: []domain.Document{{ID: "document-1", Content: "content"}}})
	var inProgress *taskInProgressError
	if !errors.As(err, &inProgress) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected non-retryable in-progress timeout, got %v", err)
	}
	if submitted.Load() != 1 {
		t.Fatalf("expected one submission for an accepted running task, got %d", submitted.Load())
	}
	if bytes.Contains(output.Bytes(), []byte("retrying batch=1")) {
		t.Fatalf("running task timeout was retried: %s", output.String())
	}
}

func TestWikipediaDocumentRejectsEmptyTextAndUsesFallbackID(t *testing.T) {
	row := wikipediaTestRow("", "https://zh.wikipedia.org/wiki/测试", "测试", "正文")
	document, ok := wikipediaDocument(row, "train_part_001.parquet", "http://dataset/train_part_001.parquet", 9)
	if !ok || document.ID == "" || document.Source.Path != "train_part_001.parquet#row=9" {
		t.Fatalf("unexpected mapped document: %#v", document)
	}
	empty := ""
	row.Text = &empty
	if _, ok := wikipediaDocument(row, "part", "url", 0); ok {
		t.Fatal("expected empty article to be skipped")
	}
}

func TestImporterQuarantinesPipelineFailures(t *testing.T) {
	datasetDirectory := t.TempDir()
	parquetPath := filepath.Join(datasetDirectory, "train_part_000.parquet")
	rows := []wikipediaRow{
		wikipediaTestRow("31", "https://zh.wikipedia.org/wiki/有效", "有效", "有效的百科正文。"),
		wikipediaTestRow("32", "https://zh.wikipedia.org/wiki/无正文", "无正文", "Category:Only"),
	}
	if err := parquet.WriteFile(parquetPath, rows); err != nil {
		t.Fatalf("write test parquet: %v", err)
	}

	quarantinePath := filepath.Join(t.TempDir(), "quarantine.jsonl")
	config := testImportConfig("", "")
	config.DatasetDir = datasetDirectory
	config.DryRun = true
	config.MaxDocuments = 2
	config.QuarantineFile = quarantinePath
	var output bytes.Buffer
	if err := newImporter(config, &output).Run(context.Background()); err != nil {
		t.Fatalf("run importer: %v", err)
	}
	file, err := os.Open(quarantinePath)
	if err != nil {
		t.Fatalf("open quarantine file: %v", err)
	}
	defer file.Close()
	var record quarantineRecord
	if err := json.NewDecoder(file).Decode(&record); err != nil {
		t.Fatalf("decode quarantine record: %v", err)
	}
	if record.DocumentID != "wikipedia-zh-32" || record.Part != "train_part_000.parquet" || record.Row != 1 || record.Reason == "" {
		t.Fatalf("unexpected quarantine record: %#v", record)
	}
	if !bytes.Contains(output.Bytes(), []byte("selected=1")) || !bytes.Contains(output.Bytes(), []byte("rejected=1")) || !bytes.Contains(output.Bytes(), []byte("chunks=1")) {
		t.Fatalf("unexpected output: %s", output.String())
	}
}

func TestImporterResumesFromCompletedBatchCheckpoint(t *testing.T) {
	datasetDirectory := t.TempDir()
	parquetPath := filepath.Join(datasetDirectory, "train_part_000.parquet")
	rows := []wikipediaRow{
		wikipediaTestRow("41", "https://zh.wikipedia.org/wiki/一", "一", "第一篇正文。"),
		wikipediaTestRow("42", "https://zh.wikipedia.org/wiki/二", "二", "第二篇正文。"),
		wikipediaTestRow("43", "https://zh.wikipedia.org/wiki/三", "三", "第三篇正文。"),
		wikipediaTestRow("44", "https://zh.wikipedia.org/wiki/四", "四", "第四篇正文。"),
	}
	if err := parquet.WriteFile(parquetPath, rows); err != nil {
		t.Fatalf("write test parquet: %v", err)
	}

	var mutex sync.Mutex
	submittedIDs := make([]string, 0, 4)
	taskIDs := make([]string, 0, 4)
	serviceServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/documents":
			var input application.IngestDocumentsRequest
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
				t.Fatalf("decode ingestion request: %v", err)
			}
			mutex.Lock()
			for _, document := range input.Documents {
				submittedIDs = append(submittedIDs, document.ID)
			}
			taskID := fmt.Sprintf("task-%d", len(taskIDs)+1)
			taskIDs = append(taskIDs, taskID)
			mutex.Unlock()
			response.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(response).Encode(application.IngestDocumentsResult{Task: domain.IngestionTask{ID: taskID, Status: domain.IngestionTaskQueued}})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/tasks":
			mutex.Lock()
			tasks := make([]domain.IngestionTask, len(taskIDs))
			for index, taskID := range taskIDs {
				tasks[index] = domain.IngestionTask{ID: taskID, Status: domain.IngestionTaskCompleted}
			}
			mutex.Unlock()
			_ = json.NewEncoder(response).Encode(application.ListIngestionTasksResult{Tasks: tasks})
		default:
			http.NotFound(response, request)
		}
	}))
	defer serviceServer.Close()

	checkpointPath := filepath.Join(t.TempDir(), "checkpoint.json")
	config := testImportConfig("", serviceServer.URL)
	config.DatasetDir = datasetDirectory
	config.BatchSize = 1
	config.CheckpointFile = checkpointPath
	config.WaitForTasks = true
	config.MaxDocuments = 2
	if err := newImporter(config, &bytes.Buffer{}).Run(context.Background()); err != nil {
		t.Fatalf("run first import: %v", err)
	}

	config.MaxDocuments = 4
	if err := newImporter(config, &bytes.Buffer{}).Run(context.Background()); err != nil {
		t.Fatalf("resume import: %v", err)
	}
	mutex.Lock()
	if fmt.Sprint(submittedIDs) != "[wikipedia-zh-41 wikipedia-zh-42 wikipedia-zh-43 wikipedia-zh-44]" {
		t.Fatalf("unexpected submitted IDs: %v", submittedIDs)
	}
	mutex.Unlock()

	config.MaxDocuments = 5
	if err := newImporter(config, &bytes.Buffer{}).Run(context.Background()); err != nil {
		t.Fatalf("finish resumed import: %v", err)
	}
	encoded, err := os.ReadFile(checkpointPath)
	if err != nil {
		t.Fatalf("read checkpoint: %v", err)
	}
	var checkpoint importCheckpoint
	if err := json.Unmarshal(encoded, &checkpoint); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	if checkpoint.CompletedDocuments != 4 || checkpoint.NextSkipRows != 4 || !checkpoint.DatasetComplete {
		t.Fatalf("unexpected checkpoint: %#v", checkpoint)
	}
}

func TestCheckpointAdvancesOnlyContiguousCompletedBatches(t *testing.T) {
	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.CheckpointFile = filepath.Join(t.TempDir(), "checkpoint.json")
	manager, _, err := openCheckpoint(config)
	if err != nil {
		t.Fatalf("open checkpoint: %v", err)
	}
	state, err := manager.CompleteBatch(2, 20, 1)
	if err != nil {
		t.Fatalf("record second batch: %v", err)
	}
	if state.CompletedDocuments != 0 || state.NextSkipRows != 0 {
		t.Fatalf("out-of-order batch advanced checkpoint: %#v", state)
	}
	state, err = manager.CompleteBatch(1, 10, 1)
	if err != nil {
		t.Fatalf("record first batch: %v", err)
	}
	if state.CompletedDocuments != 2 || state.CompletedBatches != 2 || state.NextSkipRows != 20 {
		t.Fatalf("unexpected contiguous checkpoint: %#v", state)
	}
}

func testImportConfig(datasetURL, serviceURL string) importConfig {
	return importConfig{
		DatasetURL:       datasetURL,
		ServiceURL:       serviceURL,
		PartCount:        1,
		MaxDocuments:     10,
		BatchSize:        2,
		Concurrency:      1,
		MaxAttempts:      2,
		RetryBackoff:     time.Millisecond,
		MaxBatchBytes:    1 << 20,
		MaxDownloadBytes: 10 << 20,
		ValidatePipeline: true,
		PollInterval:     time.Millisecond,
		TaskTimeout:      time.Second,
		RequestTimeout:   5 * time.Second,
	}
}

func wikipediaTestRow(id, url, title, text string) wikipediaRow {
	return wikipediaRow{ID: &id, URL: &url, Title: &title, Text: &text}
}
