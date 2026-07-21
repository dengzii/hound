package bleveindex

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestStoreSearchesChineseTextWithMetadataFiltersAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lexical")
	store, err := New(Config{Path: path})
	if err != nil {
		t.Fatalf("create lexical index: %v", err)
	}
	records := []ports.LexicalRecord{
		{
			ID:         "child-active",
			DocumentID: "doc-active",
			ChunkID:    "child-active",
			ParentID:   "parent-active",
			Content:    "混合检索同时使用向量召回和关键词召回。",
			Metadata: map[string]any{
				"status": "active",
				"topics": []string{"retrieval", "search"},
				"scope":  map[string]any{"tenant": "alpha"},
			},
		},
		{
			ID:         "child-archived",
			DocumentID: "doc-archived",
			ChunkID:    "child-archived",
			ParentID:   "parent-archived",
			Content:    "混合检索的旧版实现说明。",
			Metadata:   map[string]any{"status": "archived", "topics": []string{"search"}},
		},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert lexical records: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close lexical index: %v", err)
	}

	store, err = New(Config{Path: path})
	if err != nil {
		t.Fatalf("reopen lexical index: %v", err)
	}
	defer store.Close()
	hits, err := store.Search(context.Background(), ports.LexicalQuery{
		Collection: "documents",
		Query:      "混合检索",
		TopK:       5,
		Filter: domain.Filter{
			"status": "active",
			"topics": []string{"search", "knowledge"},
			"scope":  map[string]any{"tenant": "alpha"},
		},
	})
	if err != nil {
		t.Fatalf("search lexical index: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("unexpected filtered hits: %#v", hits)
	}
	if hits[0].ID != "child-active" || hits[0].ParentID != "parent-active" || hits[0].RecordKind != string(ports.VectorRecordChild) {
		t.Fatalf("unexpected lexical hit: %#v", hits[0])
	}
}

func TestStoreReplacesAndDeletesDocumentRecords(t *testing.T) {
	store, err := New(Config{Path: filepath.Join(t.TempDir(), "lexical")})
	if err != nil {
		t.Fatalf("create lexical index: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.Upsert(ctx, "documents", []ports.LexicalRecord{
		{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Content: "first deployment guide", Metadata: map[string]any{"status": "active"}},
		{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Content: "second deployment guide", Metadata: map[string]any{"status": "active"}},
	}); err != nil {
		t.Fatalf("upsert lexical records: %v", err)
	}
	if err := store.Replace(ctx, "documents", []string{"doc-1"}, []ports.LexicalRecord{{
		ID:         "child-1-new",
		DocumentID: "doc-1",
		ChunkID:    "child-1-new",
		ParentID:   "parent-1-new",
		Content:    "updated operations handbook",
		Metadata:   map[string]any{"status": "active"},
	}}); err != nil {
		t.Fatalf("replace document records: %v", err)
	}
	hits, err := store.Search(ctx, ports.LexicalQuery{Collection: "documents", Query: "deployment guide", TopK: 10})
	if err != nil {
		t.Fatalf("search lexical index: %v", err)
	}
	if len(hits) != 1 || hits[0].DocumentID != "doc-2" {
		t.Fatalf("replaced document's old records remain searchable: %#v", hits)
	}
	hits, err = store.Search(ctx, ports.LexicalQuery{Collection: "documents", Query: "operations handbook", TopK: 10})
	if err != nil {
		t.Fatalf("search replacement records: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "child-1-new" || hits[0].DocumentID != "doc-1" {
		t.Fatalf("replacement record is not searchable: %#v", hits)
	}

	err = store.Replace(ctx, "documents", []string{"doc-1"}, []ports.LexicalRecord{{
		ID: "invalid", DocumentID: "doc-3", Content: "invalid replacement",
	}})
	if err == nil {
		t.Fatal("expected replacement record outside the document set to fail")
	}
	hits, err = store.Search(ctx, ports.LexicalQuery{Collection: "documents", Query: "operations handbook", TopK: 10})
	if err != nil {
		t.Fatalf("search records after rejected replacement: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "child-1-new" {
		t.Fatalf("rejected replacement changed the index: %#v", hits)
	}

	if err := store.Delete(ctx, ports.DeleteSelector{Collection: "documents", Filter: domain.Filter{"status": "active"}}); err != nil {
		t.Fatalf("delete filtered records: %v", err)
	}
	hits, err = store.Search(ctx, ports.LexicalQuery{Collection: "documents", Query: "deployment guide", TopK: 10})
	if err != nil {
		t.Fatalf("search empty lexical index: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("filtered records remain searchable: %#v", hits)
	}
}

func TestStoreReplacesDocumentRecordsAcrossSearchPages(t *testing.T) {
	store, err := New(Config{Path: filepath.Join(t.TempDir(), "lexical")})
	if err != nil {
		t.Fatalf("create lexical index: %v", err)
	}
	defer store.Close()
	ctx := context.Background()
	records := make([]ports.LexicalRecord, matchingIDsPageSize+1)
	for index := range records {
		id := fmt.Sprintf("child-%04d", index)
		records[index] = ports.LexicalRecord{
			ID:         id,
			DocumentID: "doc-large",
			ChunkID:    id,
			Content:    "old paged content",
		}
	}
	if err := store.Upsert(ctx, "documents", records); err != nil {
		t.Fatalf("upsert paged lexical records: %v", err)
	}
	if err := store.Replace(ctx, "documents", []string{"doc-large"}, []ports.LexicalRecord{{
		ID:         "child-replacement",
		DocumentID: "doc-large",
		ChunkID:    "child-replacement",
		Content:    "new paged content",
	}}); err != nil {
		t.Fatalf("replace paged document records: %v", err)
	}

	index, err := store.collection("documents", false)
	if err != nil {
		t.Fatalf("open lexical collection: %v", err)
	}
	searchQuery, _, err := documentIDsQuery([]string{"doc-large"})
	if err != nil {
		t.Fatalf("prepare document query: %v", err)
	}
	ids, err := matchingIDs(ctx, index, searchQuery, nil)
	if err != nil {
		t.Fatalf("list replacement records: %v", err)
	}
	if len(ids) != 1 || ids[0] != "child-replacement" {
		t.Fatalf("unexpected replacement IDs: %#v", ids)
	}
}
