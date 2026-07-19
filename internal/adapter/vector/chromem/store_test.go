package chromem

import (
	"context"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestStorePersistsSearchesAndReportsStats(t *testing.T) {
	path := t.TempDir()
	store := openTestStore(t, path)
	ensureTestCollection(t, store, 3)
	records := []ports.VectorRecord{
		{
			ID:         "chunk-1",
			DocumentID: "doc-1",
			ChunkID:    "chunk-1",
			Vector:     []float32{1, 0, 0},
			Content:    "Go vector search guide",
			Metadata: map[string]any{
				"category":   "guide",
				"uri":        "https://example.com/guide",
				"attributes": map[string]any{"language": "zh"},
				"tags":       []string{"go", "retrieval"},
				"priority":   1,
			},
		},
		{
			ID:         "chunk-2",
			DocumentID: "doc-2",
			ChunkID:    "chunk-2",
			Vector:     []float32{0.8, 0.6, 0},
			Content:    "General retrieval guide",
			Metadata: map[string]any{
				"category":   "guide",
				"attributes": map[string]any{"language": "en"},
				"tags":       []string{"search"},
				"priority":   2,
			},
		},
		{
			ID:         "chunk-3",
			DocumentID: "doc-3",
			ChunkID:    "chunk-3",
			Vector:     []float32{0, 1, 0},
			Content:    "Unrelated note",
			Metadata:   map[string]any{"category": "note"},
		},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert records: %v", err)
	}

	hits, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{1, 0, 0},
		TopK:       2,
		Filter: domain.Filter{
			"category":   "guide",
			"attributes": map[string]any{"language": "zh"},
			"tags":       []string{"go", "missing"},
			"priority":   1.0,
		},
	})
	if err != nil {
		t.Fatalf("search records: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("unexpected hit count %d", len(hits))
	}
	if hits[0].ID != "chunk-1" || hits[0].DocumentID != "doc-1" || hits[0].URI != "https://example.com/guide" {
		t.Fatalf("unexpected hit %#v", hits[0])
	}
	assertTestStats(t, store, 3)

	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	reopened := openTestStore(t, path)
	defer reopened.Close()
	ensureTestCollection(t, reopened, 3)
	hits, err = reopened.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{1, 0, 0},
		TopK:       1,
	})
	if err != nil {
		t.Fatalf("search reopened store: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "chunk-1" {
		t.Fatalf("unexpected reopened hits %#v", hits)
	}
	assertTestStats(t, reopened, 3)
}

func TestCollectionsReturnsPersistedDefinitions(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	for _, name := range []string{"wikipedia", "documents"} {
		if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
			Name: name, Dimensions: 3, Metric: "cosine",
		}); err != nil {
			t.Fatalf("ensure collection %q: %v", name, err)
		}
	}
	collections, err := store.Collections(context.Background())
	if err != nil {
		t.Fatalf("list collections: %v", err)
	}
	if strings.Join(collections, ",") != "documents,wikipedia" {
		t.Fatalf("unexpected collections %#v", collections)
	}
}

func TestStoreDeletesByDocumentIDFilterAndID(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	ensureTestCollection(t, store, 2)
	records := []ports.VectorRecord{
		{ID: "chunk-1", DocumentID: "doc-a", Vector: []float32{1, 0}, Metadata: map[string]any{"category": "guide"}},
		{ID: "chunk-2", DocumentID: "doc-a", Vector: []float32{0.9, 0.1}, Metadata: map[string]any{"category": "note"}},
		{ID: "chunk-3", DocumentID: "doc-b", Vector: []float32{0, 1}, Metadata: map[string]any{"category": "guide"}},
		{ID: "chunk-4", DocumentID: "doc-c", Vector: []float32{0.5, 0.5}, Metadata: map[string]any{"category": "guide", "scope": map[string]any{"team": "alpha"}}},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert records: %v", err)
	}
	if err := store.Delete(context.Background(), ports.DeleteSelector{
		Collection:  "documents",
		DocumentIDs: []string{"doc-a"},
	}); err != nil {
		t.Fatalf("delete by document ID: %v", err)
	}
	assertTestStats(t, store, 2)

	if err := store.Delete(context.Background(), ports.DeleteSelector{
		Collection: "documents",
		Filter: domain.Filter{
			"category": "guide",
			"scope":    map[string]any{"team": "alpha"},
		},
	}); err != nil {
		t.Fatalf("delete by filter: %v", err)
	}
	assertTestStats(t, store, 1)

	if err := store.Delete(context.Background(), ports.DeleteSelector{
		Collection: "documents",
		IDs:        []string{"chunk-3"},
	}); err != nil {
		t.Fatalf("delete by ID: %v", err)
	}
	assertTestStats(t, store, 0)
}

func TestStoreListsRecordsWithCursorAndFilters(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	ensureTestCollection(t, store, 2)
	records := []ports.VectorRecord{
		{ID: "record-c", DocumentID: "doc-2", Kind: ports.VectorRecordSummary, Vector: []float32{0, 1}, Content: "summary"},
		{ID: "record-a", DocumentID: "doc-1", ChunkID: "record-a", Kind: ports.VectorRecordChild, Vector: []float32{1, 0}, Content: "child"},
		{ID: "record-b", DocumentID: "doc-1", ParentID: "record-b", Kind: ports.VectorRecordParent, Vector: []float32{0.8, 0.2}, Content: "parent"},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert records: %v", err)
	}

	first, err := store.List(context.Background(), ports.VectorListQuery{Collection: "documents", Limit: 2})
	if err != nil {
		t.Fatalf("list first page: %v", err)
	}
	if len(first.Records) != 2 || first.Records[0].ID != "record-a" || first.Records[1].ID != "record-b" || first.NextCursor != "record-b" {
		t.Fatalf("unexpected first page %#v", first)
	}
	second, err := store.List(context.Background(), ports.VectorListQuery{Collection: "documents", Limit: 2, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("list second page: %v", err)
	}
	if len(second.Records) != 1 || second.Records[0].ID != "record-c" || second.NextCursor != "" {
		t.Fatalf("unexpected second page %#v", second)
	}
	filtered, err := store.List(context.Background(), ports.VectorListQuery{
		Collection: "documents",
		Limit:      10,
		RecordKind: ports.VectorRecordParent,
		DocumentID: "doc-1",
	})
	if err != nil {
		t.Fatalf("list filtered records: %v", err)
	}
	if len(filtered.Records) != 1 || filtered.Records[0].ID != "record-b" || filtered.Records[0].Content != "parent" {
		t.Fatalf("unexpected filtered records %#v", filtered)
	}
}

func TestStoreFiltersChildrenAndGetsParent(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	ensureTestCollection(t, store, 2)
	records := []ports.VectorRecord{
		{ID: "parent-1", DocumentID: "doc-1", ParentID: "parent-1", Kind: ports.VectorRecordParent, Vector: []float32{1, 0}, Content: "large parent"},
		{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Kind: ports.VectorRecordChild, Vector: []float32{1, 0}, Content: "small child"},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert parent-child records: %v", err)
	}
	hits, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{1, 0},
		TopK:       10,
		RecordKind: ports.VectorRecordChild,
	})
	if err != nil {
		t.Fatalf("search child records: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "child-1" || hits[0].ParentID != "parent-1" || hits[0].RecordKind != "child" {
		t.Fatalf("unexpected child hits: %#v", hits)
	}
	parents, err := store.Get(context.Background(), "documents", []string{"parent-1"})
	if err != nil {
		t.Fatalf("get parent record: %v", err)
	}
	if len(parents) != 1 || parents[0].Content != "large parent" || parents[0].RecordKind != "parent" {
		t.Fatalf("unexpected parent records: %#v", parents)
	}
}

func TestStoreSearchesSummariesAndRestrictsCandidateDocuments(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	ensureTestCollection(t, store, 2)
	records := []ports.VectorRecord{
		{ID: "summary-1", DocumentID: "doc-1", Kind: ports.VectorRecordSummary, Vector: []float32{1, 0}, Content: "document one summary"},
		{ID: "summary-2", DocumentID: "doc-2", Kind: ports.VectorRecordSummary, Vector: []float32{0, 1}, Content: "document two summary"},
		{ID: "child-1", DocumentID: "doc-1", ChunkID: "child-1", ParentID: "parent-1", Kind: ports.VectorRecordChild, Vector: []float32{1, 0}, Content: "document one child"},
		{ID: "child-2", DocumentID: "doc-2", ChunkID: "child-2", ParentID: "parent-2", Kind: ports.VectorRecordChild, Vector: []float32{0.8, 0.2}, Content: "document two child"},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert summary hierarchy: %v", err)
	}
	summaries, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{1, 0},
		TopK:       10,
		RecordKind: ports.VectorRecordSummary,
	})
	if err != nil {
		t.Fatalf("search summaries: %v", err)
	}
	if len(summaries) != 2 || summaries[0].ID != "summary-1" || summaries[0].RecordKind != "summary" {
		t.Fatalf("unexpected summary hits: %#v", summaries)
	}
	candidates, err := store.Search(context.Background(), ports.VectorQuery{
		Collection:  "documents",
		Vector:      []float32{1, 0},
		TopK:        10,
		RecordKind:  ports.VectorRecordChild,
		DocumentIDs: []string{"doc-2"},
	})
	if err != nil {
		t.Fatalf("search candidate document children: %v", err)
	}
	if len(candidates) != 1 || candidates[0].ID != "child-2" || candidates[0].DocumentID != "doc-2" {
		t.Fatalf("unexpected candidate child hits: %#v", candidates)
	}
}

func TestEnsureCollectionValidatesMetricAndPersistedDimensions(t *testing.T) {
	path := t.TempDir()
	store := openTestStore(t, path)
	ensureTestCollection(t, store, 3)
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "dot-products",
		Dimensions: 3,
		Metric:     "dot",
	}); err == nil || !strings.Contains(err.Error(), "only supports cosine") {
		t.Fatalf("unexpected metric error %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reopened := openTestStore(t, path)
	defer reopened.Close()
	err := reopened.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: 4,
		Metric:     "cosine",
	})
	if err == nil || !strings.Contains(err.Error(), "has dimension 3") {
		t.Fatalf("unexpected dimension error %v", err)
	}
}

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := New(Config{Path: path})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return store
}

func ensureTestCollection(t *testing.T, store *Store, dimensions int) {
	t.Helper()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: dimensions,
		Metric:     "cosine",
	}); err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
}

func assertTestStats(t *testing.T, store *Store, expected uint64) {
	t.Helper()
	stats, err := store.Stats(context.Background(), "documents")
	if err != nil {
		t.Fatalf("read stats: %v", err)
	}
	if stats.Status != "healthy" || stats.PointsCount != expected || stats.IndexedVectorsCount != expected || stats.SegmentsCount != 1 {
		t.Fatalf("unexpected stats %#v", stats)
	}
}
