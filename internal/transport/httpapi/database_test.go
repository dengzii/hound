package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dengzii/hound/internal/adapter/vector/chromem"
	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/ports"
)

func TestDatabaseRecordListAndDeleteRoutes(t *testing.T) {
	store, err := chromem.New(chromem.Config{Path: t.TempDir()})
	if err != nil {
		t.Fatalf("open chromem store: %v", err)
	}
	defer store.Close()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{Name: "documents", Dimensions: 2, Metric: "cosine"}); err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
	if err := store.Upsert(context.Background(), "documents", []ports.VectorRecord{
		{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Kind: ports.VectorRecordChild, Vector: []float32{1, 0}, Content: "child one"},
		{ID: "parent-1", DocumentID: "doc-1", ParentID: "parent-1", Kind: ports.VectorRecordParent, Vector: []float32{1, 0}, Content: "parent one"},
		{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Kind: ports.VectorRecordChild, Vector: []float32{0, 1}, Content: "child two"},
	}); err != nil {
		t.Fatalf("upsert records: %v", err)
	}
	service := application.NewService(application.Dependencies{
		Options:     application.Options{DefaultCollection: "documents"},
		VectorStore: store,
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	listRequest := httptest.NewRequest(http.MethodGet, "/api/v1/admin/database/records?limit=10&kind=child", nil)
	listResponse := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("unexpected list status %d: %s", listResponse.Code, listResponse.Body.String())
	}
	var list application.ListDatabaseRecordsResult
	if err := json.Unmarshal(listResponse.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if list.Collection != "documents" || len(list.Records) != 2 || list.Records[0].RecordKind != "child" {
		t.Fatalf("unexpected records %#v", list)
	}

	deleteRecordRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/database/records?id=child-2", nil)
	deleteRecordResponse := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(deleteRecordResponse, deleteRecordRequest)
	if deleteRecordResponse.Code != http.StatusNoContent {
		t.Fatalf("unexpected record delete status %d: %s", deleteRecordResponse.Code, deleteRecordResponse.Body.String())
	}
	deleteDocumentRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/database/documents?document_id=doc-1", nil)
	deleteDocumentResponse := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(deleteDocumentResponse, deleteDocumentRequest)
	if deleteDocumentResponse.Code != http.StatusNoContent {
		t.Fatalf("unexpected document delete status %d: %s", deleteDocumentResponse.Code, deleteDocumentResponse.Body.String())
	}
	stats, err := store.Stats(context.Background(), "documents")
	if err != nil {
		t.Fatalf("read final stats: %v", err)
	}
	if stats.PointsCount != 0 {
		t.Fatalf("expected all records deleted, got %#v", stats)
	}
}

func TestListCollectionsRoute(t *testing.T) {
	store, err := chromem.New(chromem.Config{Path: t.TempDir()})
	if err != nil {
		t.Fatalf("open chromem store: %v", err)
	}
	defer store.Close()
	for _, name := range []string{"wikipedia", "documents"} {
		if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{Name: name, Dimensions: 2, Metric: "cosine"}); err != nil {
			t.Fatalf("ensure collection %q: %v", name, err)
		}
	}
	service := application.NewService(application.Dependencies{
		Options:     application.Options{DefaultCollection: "documents"},
		VectorStore: store,
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/collections", nil)
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected list status %d: %s", response.Code, response.Body.String())
	}
	var result application.ListCollectionsResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode collections: %v", err)
	}
	if result.DefaultCollection != "documents" || len(result.Collections) != 2 || result.Collections[0] != "documents" || result.Collections[1] != "wikipedia" {
		t.Fatalf("unexpected collections %#v", result)
	}
	invalidRequest := httptest.NewRequest(http.MethodGet, "/api/v1/collections?unknown=true", nil)
	invalidResponse := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(invalidResponse, invalidRequest)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("unexpected query validation status %d: %s", invalidResponse.Code, invalidResponse.Body.String())
	}
}

func TestDatabaseStatusRouteUsesSelectedCollection(t *testing.T) {
	store, err := chromem.New(chromem.Config{Path: t.TempDir()})
	if err != nil {
		t.Fatalf("open chromem store: %v", err)
	}
	defer store.Close()
	for _, name := range []string{"documents", "wikipedia"} {
		if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{Name: name, Dimensions: 2, Metric: "cosine"}); err != nil {
			t.Fatalf("ensure collection %q: %v", name, err)
		}
	}
	if err := store.Upsert(context.Background(), "wikipedia", []ports.VectorRecord{
		{ID: "wiki-1", DocumentID: "doc-1", Kind: ports.VectorRecordChild, Vector: []float32{1, 0}, Content: "wikipedia"},
	}); err != nil {
		t.Fatalf("upsert wikipedia record: %v", err)
	}
	service := application.NewService(application.Dependencies{
		Options:     application.Options{DefaultCollection: "documents"},
		VectorStore: store,
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/database?collection=wikipedia", nil)
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	var result application.DatabaseStatusResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode database status: %v", err)
	}
	if result.Collection != "wikipedia" || result.PointsCount != 1 {
		t.Fatalf("unexpected database status %#v", result)
	}
}

func TestDatabaseRecordRoutesValidateQueries(t *testing.T) {
	service := application.NewService(application.Dependencies{
		Options:     application.Options{DefaultCollection: "documents"},
		VectorStore: &uploadVectorStoreStub{},
	})
	server, err := New(Options{Listen: "127.0.0.1:0", MaxBodyBytes: 4096, API: service})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	for _, target := range []string{
		"/api/v1/admin/database?unknown=true",
		"/api/v1/admin/database/records?limit=101",
		"/api/v1/admin/database/records?kind=unknown",
		"/api/v1/admin/database/records?unknown=true",
	} {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		response := httptest.NewRecorder()
		server.server.Handler.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("unexpected status %d for %s: %s", response.Code, target, response.Body.String())
		}
	}
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/database/records", nil)
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unexpected missing id status %d: %s", response.Code, response.Body.String())
	}
}
