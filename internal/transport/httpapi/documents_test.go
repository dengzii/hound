package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	uploadlocal "github.com/dengzii/hound/internal/adapter/upload/local"
	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestDocumentUploadAndTaskListRoutes(t *testing.T) {
	vectorStore := &uploadVectorStoreStub{}
	uploadStore := newUploadTestStore(t)
	service := application.NewService(application.Dependencies{
		Options: application.Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: preprocessorsmart.New(preprocessorsmart.Config{}),
		Chunker:      smart.New(smart.Config{DefaultSize: 800, DefaultOverlap: 120}),
		UploadStore:  uploadStore,
		Embedder:     uploadEmbedderStub{},
		VectorStore:  vectorStore,
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Errorf("close service: %v", err)
		}
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service, UploadStore: uploadStore})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if err := writer.WriteField("collection", "books"); err != nil {
		t.Fatalf("write collection: %v", err)
	}
	if err := writer.WriteField("document_type", "book"); err != nil {
		t.Fatalf("write document type: %v", err)
	}
	if err := writer.WriteField("metadata", `{"source":"upload","content_type":"book","content_subtype":"textbook","retrieval_intents":["conceptual"],"topics":["indexing"]}`); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	for key, value := range map[string]string{
		"source_type": "git",
		"source_uri":  "https://example.com/repository",
		"source_path": "docs/guide.txt",
		"page":        "2",
		"section":     "Architecture",
	} {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("write %s: %v", key, err)
		}
	}
	file, err := writer.CreateFormFile("files", "guide.txt")
	if err != nil {
		t.Fatalf("create upload file: %v", err)
	}
	if _, err := file.Write([]byte("uploaded content")); err != nil {
		t.Fatalf("write upload file: %v", err)
	}
	if err := writer.WriteField("strategy", "text"); err != nil {
		t.Fatalf("write trailing strategy: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/documents/upload", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("unexpected upload response: %d %s", response.Code, response.Body.String())
	}
	var accepted application.IngestDocumentsResult
	if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if accepted.Task.Status != domain.IngestionTaskQueued || accepted.Task.Collection != "books" || accepted.Task.DocumentTitles[0] != "guide.txt" {
		t.Fatalf("unexpected accepted task: %#v", accepted.Task)
	}

	listRequest := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?limit=10", nil)
	listResponse := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("unexpected task list response: %d %s", listResponse.Code, listResponse.Body.String())
	}
	var list application.ListIngestionTasksResult
	if err := json.Unmarshal(listResponse.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode task list response: %v", err)
	}
	if list.Total != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != accepted.Task.ID {
		t.Fatalf("unexpected task list: %#v", list)
	}
	if list.Queue.Capacity != 4 || list.Queue.Workers != 1 {
		t.Fatalf("unexpected queue status: %#v", list.Queue)
	}

	deadline := time.After(2 * time.Second)
	for {
		if records := vectorStore.snapshot(); len(records) == 1 {
			var child ports.VectorRecord
			for _, record := range records {
				if record.Kind == ports.VectorRecordChild {
					child = record
				}
			}
			if child.Content != "uploaded content" || child.Metadata["source"] != "upload" || child.Metadata["title"] != "guide.txt" {
				t.Fatalf("unexpected uploaded vector record: %#v", child)
			}
			if child.ID != child.ParentID || child.ParentContent != "uploaded content" || child.ParentMetadata["title"] != "guide.txt" {
				t.Fatalf("unexpected uploaded parent carrier: %#v", child)
			}
			if child.Metadata["content_type"] != "book" || child.Metadata["content_subtype"] != "textbook" ||
				child.Metadata["chunk_role"] != "body" || child.Metadata["status"] != "active" {
				t.Fatalf("unexpected uploaded retrieval metadata: %#v", child.Metadata)
			}
			if child.Metadata["source_type"] != "git" || child.Metadata["source_uri"] != "https://example.com/repository" ||
				child.Metadata["source_path"] != "docs/guide.txt" || child.Metadata["filename"] != "guide.txt" ||
				child.Metadata["file_size"] != int64(len("uploaded content")) || child.Metadata["page"] != 2 ||
				child.Metadata["section"] != "Architecture" || child.Metadata["task_id"] != accepted.Task.ID ||
				child.Metadata["chunk_index"] != 0 || child.Metadata["start_char"] != 0 ||
				child.Metadata["end_char"] != utf8.RuneCountInString("uploaded content") {
				t.Fatalf("unexpected uploaded source metadata: %#v", child.Metadata)
			}
			if records[0].Metadata["preprocessing_strategy"] != "text" || records[0].Metadata["chunking_strategy"] != "text" || records[0].Metadata["offset_basis"] != "preprocessed_text" {
				t.Fatalf("unexpected uploaded chunking metadata: %#v", records[0].Metadata)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("uploaded document was not stored")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestDocumentUploadRejectsMissingFile(t *testing.T) {
	uploadStore := newUploadTestStore(t)
	service := application.NewService(application.Dependencies{UploadStore: uploadStore})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service, UploadStore: uploadStore})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("collection", "documents")
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/documents/upload", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "at least one file") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

func TestDocumentUploadRejectsOversizedBody(t *testing.T) {
	uploadStore := newUploadTestStore(t)
	service := application.NewService(application.Dependencies{UploadStore: uploadStore})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 64, API: service, UploadStore: uploadStore})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	file, err := writer.CreateFormFile("files", "large.txt")
	if err != nil {
		t.Fatalf("create upload file: %v", err)
	}
	if _, err := file.Write(bytes.Repeat([]byte("x"), 256)); err != nil {
		t.Fatalf("write upload file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/documents/upload", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge || !strings.Contains(response.Body.String(), `"code":"request_too_large"`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

func TestDocumentUploadRemovesPersistedFileWhenTrailingFieldIsInvalid(t *testing.T) {
	root := t.TempDir()
	uploadStore, err := uploadlocal.New(uploadlocal.Config{Root: root})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	service := application.NewService(application.Dependencies{UploadStore: uploadStore})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service, UploadStore: uploadStore})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	file, err := writer.CreateFormFile("files", "guide.txt")
	if err != nil {
		t.Fatalf("create upload file: %v", err)
	}
	if _, err := file.Write([]byte("persist then reject")); err != nil {
		t.Fatalf("write upload file: %v", err)
	}
	if err := writer.WriteField("unknown", "value"); err != nil {
		t.Fatalf("write unknown field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/documents/upload", body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
	regularFiles := 0
	if err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			regularFiles++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk upload storage: %v", err)
	}
	if regularFiles != 0 {
		t.Fatalf("invalid upload left %d persisted files", regularFiles)
	}
}

func TestTaskListRejectsInvalidStatus(t *testing.T) {
	service := application.NewService(application.Dependencies{})
	defer service.Close(context.Background())
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?status=unknown", nil)
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}

type uploadEmbedderStub struct{}

func newUploadTestStore(t *testing.T) ports.UploadStore {
	t.Helper()
	store, err := uploadlocal.New(uploadlocal.Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	return store
}

func (uploadEmbedderStub) Embed(_ context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	result := make([]domain.Embedding, len(inputs))
	for index := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{1, 2}}
	}
	return result, nil
}

func (uploadEmbedderStub) Model() string { return "upload-embedder" }

func (uploadEmbedderStub) Dimensions() int { return 2 }

type uploadVectorStoreStub struct {
	mu      sync.Mutex
	records []ports.VectorRecord
}

func (*uploadVectorStoreStub) Close() error { return nil }

func (*uploadVectorStoreStub) EnsureCollection(context.Context, ports.CollectionSpec) error {
	return nil
}

func (store *uploadVectorStoreStub) Upsert(_ context.Context, _ string, records []ports.VectorRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.records = append([]ports.VectorRecord(nil), records...)
	return nil
}

func (*uploadVectorStoreStub) Get(context.Context, string, []string) ([]domain.SearchHit, error) {
	return nil, nil
}

func (*uploadVectorStoreStub) Search(context.Context, ports.VectorQuery) ([]domain.SearchHit, error) {
	return nil, nil
}

func (*uploadVectorStoreStub) List(context.Context, ports.VectorListQuery) (ports.VectorRecordPage, error) {
	return ports.VectorRecordPage{Records: []ports.VectorRecord{}}, nil
}

func (*uploadVectorStoreStub) Delete(context.Context, ports.DeleteSelector) error { return nil }

func (*uploadVectorStoreStub) Ping(context.Context) error { return nil }

func (*uploadVectorStoreStub) Stats(context.Context, string) (ports.VectorStoreStats, error) {
	return ports.VectorStoreStats{}, nil
}

func (store *uploadVectorStoreStub) snapshot() []ports.VectorRecord {
	store.mu.Lock()
	defer store.mu.Unlock()
	return append([]ports.VectorRecord(nil), store.records...)
}
