package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/adapter/chunker/plain"
	chunkersmart "github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	uploadlocal "github.com/dengzii/hound/internal/adapter/upload/local"
	"github.com/dengzii/hound/internal/adapter/vector/chromem"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestIngestDocumentsProcessesQueuedTask(t *testing.T) {
	vectorStore := &ingestionVectorStoreStub{}
	service := newIngestionTestService(vectorStore, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	fileSize := int64(1234)
	page := 3
	request := IngestDocumentsRequest{
		Documents: []domain.Document{{
			URI:      "https://example.com/guide",
			Title:    "guide.txt",
			Content:  "hello world",
			MIMEType: "text/plain",
			Source: &domain.DocumentSource{
				Type:     "web",
				URI:      "https://source.example/guide",
				Path:     "guides/start.txt",
				Filename: "start.txt",
				FileSize: &fileSize,
				Page:     &page,
				Section:  "Getting started",
			},
			Metadata: map[string]any{
				"source":            "test",
				"content_type":      "qa",
				"content_subtype":   "faq",
				"retrieval_intents": []string{"factoid", "how_to"},
				"quality_score":     0.9,
			},
		}},
	}
	result, err := service.IngestDocuments(context.Background(), request)
	if err != nil {
		t.Fatalf("enqueue document: %v", err)
	}
	if result.Task.Status != domain.IngestionTaskQueued || result.Task.DocumentCount != 1 {
		t.Fatalf("unexpected accepted task: %#v", result.Task)
	}
	if len(result.Task.DocumentIDs) != 1 || !strings.HasPrefix(result.Task.DocumentIDs[0], "doc-") {
		t.Fatalf("unexpected document IDs: %#v", result.Task.DocumentIDs)
	}
	if len(result.Task.DocumentTitles) != 1 || result.Task.DocumentTitles[0] != "guide.txt" {
		t.Fatalf("unexpected document titles: %#v", result.Task.DocumentTitles)
	}

	completed := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)
	if completed.ProcessedDocuments != 1 || completed.CreatedParents != 1 || completed.CreatedChunks != 3 || completed.StartedAt == nil || completed.FinishedAt == nil {
		t.Fatalf("unexpected completed task: %#v", completed)
	}
	records, deletes := vectorStore.snapshot()
	if len(records) != 3 || len(deletes) != 1 || deletes[0].DocumentIDs[0] != result.Task.DocumentIDs[0] {
		t.Fatalf("unexpected vector operations: records=%#v deletes=%#v", records, deletes)
	}
	parentRecords := recordsOfKind(records, ports.VectorRecordParent)
	childRecords := recordsOfKind(records, ports.VectorRecordChild)
	if len(parentRecords) != 0 || len(childRecords) != 3 {
		t.Fatalf("unexpected physical parent or child records: parents=%#v children=%#v", parentRecords, childRecords)
	}
	if childRecords[0].ParentID != childRecords[0].ID || childRecords[0].ParentContent != "hello world" || childRecords[0].ParentMetadata["parent_index"] != 0 {
		t.Fatalf("unexpected parent carrier: %#v", childRecords[0])
	}
	for _, record := range childRecords[1:] {
		if record.ParentID != childRecords[0].ID || record.ParentContent != "" || record.ParentMetadata != nil {
			t.Fatalf("unexpected parent sibling: %#v", record)
		}
	}
	for index, record := range childRecords {
		if record.ID != record.ChunkID || record.DocumentID != result.Task.DocumentIDs[0] || len(record.Vector) != 2 {
			t.Fatalf("unexpected vector record at %d: %#v", index, record)
		}
		if record.Metadata["uri"] != request.Documents[0].URI || record.Metadata["title"] != request.Documents[0].Title || record.Metadata["source"] != "test" {
			t.Fatalf("unexpected vector metadata at %d: %#v", index, record.Metadata)
		}
		if record.Metadata["content_type"] != "qa" || record.Metadata["content_subtype"] != "faq" ||
			record.Metadata["chunk_role"] != "qa_pair" || record.Metadata["status"] != "active" ||
			record.Metadata["quality_score"] != 0.9 {
			t.Fatalf("unexpected retrieval metadata at %d: %#v", index, record.Metadata)
		}
		contentHash := sha256.Sum256([]byte(request.Documents[0].Content))
		if record.Metadata["source_type"] != "web" || record.Metadata["source_uri"] != "https://source.example/guide" ||
			record.Metadata["source_path"] != "guides/start.txt" || record.Metadata["filename"] != "start.txt" ||
			record.Metadata["file_size"] != fileSize || record.Metadata["content_sha256"] != hex.EncodeToString(contentHash[:]) ||
			record.Metadata["page"] != page || record.Metadata["section"] != "Getting started" {
			t.Fatalf("unexpected source metadata at %d: %#v", index, record.Metadata)
		}
		if record.Metadata["task_id"] != result.Task.ID || record.Metadata["chunk_index"] != index {
			t.Fatalf("unexpected task metadata at %d: %#v", index, record.Metadata)
		}
		if record.Metadata["chunk_content_sha256"] == "" {
			t.Fatalf("missing chunk content hash at %d: %#v", index, record.Metadata)
		}
		starts := []int{0, 4, 8}
		ends := []int{5, 9, 11}
		if record.Metadata["start_char"] != starts[index] || record.Metadata["end_char"] != ends[index] {
			t.Fatalf("unexpected chunk range metadata at %d: %#v", index, record.Metadata)
		}
		if _, err := time.Parse(time.RFC3339Nano, record.Metadata["ingested_at"].(string)); err != nil {
			t.Fatalf("unexpected ingested_at at %d: %v", index, err)
		}
	}

	list, err := service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{
		Status: domain.IngestionTaskCompleted,
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if list.Total != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != result.Task.ID {
		t.Fatalf("unexpected task list: %#v", list)
	}
}

func TestIngestDocumentsSynchronizesLexicalChildRecords(t *testing.T) {
	vectorStore := &ingestionVectorStoreStub{}
	lexicalIndex := &ingestionLexicalIndexStub{}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 5, DefaultOverlap: 1}),
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  vectorStore,
		LexicalIndex: lexicalIndex,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{ID: "doc-lexical", Content: "hello lexical search"}},
	})
	if err != nil {
		t.Fatalf("enqueue lexical document: %v", err)
	}
	waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)
	replacement := lexicalIndex.replacementSnapshot()
	if replacement.calls != 1 || replacement.collection != "documents" || len(replacement.records) != 5 ||
		len(replacement.documentIDs) != 1 || replacement.documentIDs[0] != "doc-lexical" {
		t.Fatalf("unexpected lexical replacement: %#v", replacement)
	}
	for index, record := range replacement.records {
		if record.ID == "" || record.ID != record.ChunkID || record.DocumentID != "doc-lexical" || record.ParentID == "" || record.Content == "" {
			t.Fatalf("unexpected lexical record at %d: %#v", index, record)
		}
		if record.Metadata["task_id"] != result.Task.ID || record.Metadata["chunk_index"] != index {
			t.Fatalf("unexpected lexical metadata at %d: %#v", index, record.Metadata)
		}
	}
}

func TestIngestDocumentsBatchesLexicalReplacementAcrossTask(t *testing.T) {
	lexicalIndex := &ingestionLexicalIndexStub{}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 20}),
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  &ingestionVectorStoreStub{},
		LexicalIndex: lexicalIndex,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{Documents: []domain.Document{
		{ID: "doc-alpha", Content: "alpha"},
		{ID: "doc-beta", Content: "beta"},
	}})
	if err != nil {
		t.Fatalf("enqueue documents: %v", err)
	}
	completed := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)
	if completed.ProcessedDocuments != 2 {
		t.Fatalf("unexpected task progress: %#v", completed)
	}
	replacement := lexicalIndex.replacementSnapshot()
	if replacement.calls != 1 || len(replacement.documentIDs) != 2 || len(replacement.records) != 2 {
		t.Fatalf("expected one task-level lexical replacement, got %#v", replacement)
	}
	if replacement.documentIDs[0] != "doc-alpha" || replacement.documentIDs[1] != "doc-beta" {
		t.Fatalf("unexpected replacement document IDs: %#v", replacement.documentIDs)
	}
}

func TestIngestDocumentsReportsNoProgressWhenLexicalReplacementFails(t *testing.T) {
	lexicalIndex := &ingestionLexicalIndexStub{replaceError: errors.New("lexical disk full")}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 20}),
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  &ingestionVectorStoreStub{},
		LexicalIndex: lexicalIndex,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{Documents: []domain.Document{
		{ID: "doc-alpha", Content: "alpha"},
		{ID: "doc-beta", Content: "beta"},
	}})
	if err != nil {
		t.Fatalf("enqueue documents: %v", err)
	}
	failed := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskFailed)
	if failed.ProcessedDocuments != 0 || !strings.Contains(failed.Error, "lexical disk full") {
		t.Fatalf("unexpected failed task progress: %#v", failed)
	}
	if replacement := lexicalIndex.replacementSnapshot(); replacement.calls != 1 {
		t.Fatalf("unexpected lexical replacement attempts: %#v", replacement)
	}
}

func TestIngestDocumentsCreatesHierarchicalSummariesAndContextualEmbeddings(t *testing.T) {
	vectorStore := &ingestionVectorStoreStub{}
	embedder := &capturingIngestionEmbedder{}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
			Summary: SummaryOptions{
				Enabled:          true,
				MinDocumentChars: 1,
				MinParentCount:   100,
			},
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 8, DefaultParentSize: 8}),
		Embedder:     embedder,
		VectorStore:  vectorStore,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{
			ID:      "encyclopedia-entry",
			Title:   "Vector database",
			Content: "A vector database stores embeddings for semantic retrieval.",
			Metadata: map[string]any{
				"content_type": "encyclopedia",
				"entity_name":  "Vector database",
			},
		}},
	})
	if err != nil {
		t.Fatalf("enqueue summarized document: %v", err)
	}
	task := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)
	records, _ := vectorStore.snapshot()
	summaryRecords := recordsOfKind(records, ports.VectorRecordSummary)
	parentCarriers := parentCarrierRecords(records)
	if task.CreatedSummaries != 1+len(parentCarriers) || task.CreatedParents != len(parentCarriers) || len(summaryRecords) != task.CreatedSummaries {
		t.Fatalf("unexpected summary progress or records: task=%#v records=%#v", task, summaryRecords)
	}
	documentSummaries := 0
	sectionSummaries := 0
	for _, record := range summaryRecords {
		if record.DocumentID != "encyclopedia-entry" || record.Metadata["summary_strategy"] != extractiveSummaryStrategy || record.Metadata["summary_input_sha256"] == "" {
			t.Fatalf("unexpected summary identity or metadata: %#v", record)
		}
		switch record.Metadata["summary_scope"] {
		case "document":
			documentSummaries++
			if !strings.Contains(record.Content, "Title: Vector database") {
				t.Fatalf("document summary lacks title context: %q", record.Content)
			}
		case "section":
			sectionSummaries++
		default:
			t.Fatalf("unexpected summary scope: %#v", record.Metadata)
		}
	}
	if documentSummaries != 1 || sectionSummaries != len(parentCarriers) {
		t.Fatalf("unexpected summary scopes: document=%d section=%d", documentSummaries, sectionSummaries)
	}
	inputs := embedder.snapshot()
	childRecords := recordsOfKind(records, ports.VectorRecordChild)
	if len(inputs) != len(childRecords)+len(summaryRecords) || !strings.HasPrefix(inputs[0], "Title: Vector database\nContent:\n") {
		t.Fatalf("unexpected contextual embedding inputs: %#v", inputs)
	}
}

func TestIngestWikipediaProfileRoutesCollectionAndAppliesStrategy(t *testing.T) {
	vectorStore := &ingestionVectorStoreStub{}
	embedder := &capturingIngestionEmbedder{}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			VectorMetric:       "cosine",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
			Summary:            SummaryOptions{Enabled: true, MinDocumentChars: 10000, MinParentCount: 8},
		},
		Preprocessor: testPreprocessor(),
		Chunker: chunkersmart.New(chunkersmart.Config{
			DefaultSize:       800,
			DefaultOverlap:    120,
			DefaultParentSize: 2400,
		}),
		Embedder:    embedder,
		VectorStore: vectorStore,
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		DocumentType: IngestionDocumentTypeWikipedia,
		Documents: []domain.Document{{
			ID:      "wikipedia-zh-1",
			Title:   "向量数据库",
			Content: "向量数据库用于语义检索。\n\n== 历史 ==\n\n这是历史章节。",
		}},
	})
	if err != nil {
		t.Fatalf("enqueue Wikipedia article: %v", err)
	}
	if result.Task.Collection != "wikipedia" {
		t.Fatalf("unexpected routed collection: %#v", result.Task)
	}
	task := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)
	if task.CreatedSummaries < 1 {
		t.Fatalf("Wikipedia lead should produce a document summary: %#v", task)
	}
	records, _ := vectorStore.snapshot()
	children := recordsOfKind(records, ports.VectorRecordChild)
	if len(children) != 2 {
		t.Fatalf("expected lead and history child records, got %#v", children)
	}
	if children[0].Metadata["ingestion_document_type"] != "wikipedia" ||
		children[0].Metadata["content_type"] != "encyclopedia" ||
		children[0].Metadata["preprocessing_strategy"] != "wikipedia" ||
		children[0].Metadata["chunking_strategy"] != "wikipedia" ||
		children[0].Metadata["wikipedia_lead"] != true {
		t.Fatalf("unexpected Wikipedia child metadata: %#v", children[0].Metadata)
	}
	collections := vectorStore.collectionSnapshot()
	if len(collections) != 1 || collections[0].Name != "wikipedia" || collections[0].Dimensions != 2 || collections[0].Metric != "cosine" {
		t.Fatalf("unexpected prepared collections: %#v", collections)
	}
	inputs := embedder.snapshot()
	if len(inputs) == 0 || !strings.HasPrefix(inputs[0], "Title: 向量数据库\nSection: Lead\nContent:\n") {
		t.Fatalf("unexpected Wikipedia embedding inputs: %#v", inputs)
	}
}

func TestIngestDocumentTypeRejectsConflictingCollectionAndMetadata(t *testing.T) {
	service := newIngestionTestService(&ingestionVectorStoreStub{}, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	_, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		DocumentType: IngestionDocumentTypeWikipedia,
		Collection:   "documents",
		Documents:    []domain.Document{{Content: "article"}},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "conflicts with document_type") {
		t.Fatalf("expected collection conflict, got %v", err)
	}

	_, err = service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		DocumentType: IngestionDocumentTypeWikipedia,
		Documents: []domain.Document{{
			Content:  "article",
			Metadata: map[string]any{"content_type": "book"},
		}},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "metadata.content_type") {
		t.Fatalf("expected metadata conflict, got %v", err)
	}
}

func TestIngestDocumentsRejectsInvalidRetrievalMetadata(t *testing.T) {
	service := newIngestionTestService(&ingestionVectorStoreStub{}, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	_, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{
			Content:  "content",
			Metadata: map[string]any{"content_type": "video"},
		}},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "metadata.content_type") {
		t.Fatalf("expected invalid content type, got %v", err)
	}
}

func TestIngestUploadedDocumentsChunksPersistedFileInBackground(t *testing.T) {
	uploadStore, err := uploadlocal.New(uploadlocal.Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	stored, err := uploadStore.Save(context.Background(), ports.SaveUploadRequest{
		Filename: "guide.txt",
		MIMEType: "text/plain",
		Content:  strings.NewReader("background content"),
	})
	if err != nil {
		t.Fatalf("save upload: %v", err)
	}
	preprocessor := &blockingUploadedPreprocessor{started: make(chan struct{}), release: make(chan struct{})}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 1,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: preprocessor,
		Chunker:      plain.New(plain.Config{DefaultSize: 100}),
		UploadStore:  uploadStore,
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  &ingestionVectorStoreStub{},
	})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestUploadedDocuments(context.Background(), IngestUploadedDocumentsRequest{Files: []ports.StoredUpload{stored}})
	if err != nil {
		t.Fatalf("enqueue uploaded document: %v", err)
	}
	if result.Task.Status != domain.IngestionTaskQueued {
		t.Fatalf("unexpected accepted task: %#v", result.Task)
	}
	select {
	case <-preprocessor.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background chunking did not start")
	}
	close(preprocessor.release)
	waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)

	file, err := uploadStore.Open(context.Background(), stored.Key)
	if err != nil {
		t.Fatalf("persisted upload was removed: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close persisted upload: %v", err)
	}
}

func TestIngestDocumentsRejectsMismatchedContentHash(t *testing.T) {
	service := newIngestionTestService(&ingestionVectorStoreStub{}, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	_, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{
			Content: "content",
			Source:  &domain.DocumentSource{ContentSHA256: strings.Repeat("0", sha256.Size*2)},
		}},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected content hash mismatch, got %v", err)
	}
}

func TestIngestDocumentsRejectsDuplicateContentInRequest(t *testing.T) {
	service := newIngestionTestService(&ingestionVectorStoreStub{}, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	_, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{
			{ID: "first", Title: "First", Content: "same content"},
			{ID: "second", Title: "Second", Content: "same content"},
		},
	})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "documents[1].content duplicates documents[0].content") {
		t.Fatalf("expected duplicate content error, got %v", err)
	}
}

func TestPrepareChunkedDocumentRemovesExactChunkDuplicates(t *testing.T) {
	content := strings.Repeat("repeated document chunk ", 6)
	firstParent := &domain.ParentChunk{Content: content, Start: 0, End: len([]rune(content)), Position: 2}
	secondParent := &domain.ParentChunk{Content: content, Start: 200, End: 200 + len([]rune(content)), Position: 7}
	prepared, err := prepareChunkedDocument("documents", domain.Document{ID: "dedupe-document"}, []domain.Chunk{
		{Content: content, Start: 0, End: len([]rune(content)), Position: 4, Parent: firstParent, Metadata: map[string]any{"chunking_strategy": "text"}},
		{Content: strings.Join(strings.Fields(content), "  "), Start: 200, End: 200 + len([]rune(content)), Position: 9, Parent: secondParent, Metadata: map[string]any{"chunking_strategy": "text"}},
	})
	if err != nil {
		t.Fatalf("prepare duplicate chunks: %v", err)
	}
	if len(prepared.Chunks) != 1 || len(prepared.Parents) != 1 || prepared.Chunks[0].Position != 0 || prepared.Parents[0].Position != 0 {
		t.Fatalf("unexpected prepared duplicate filtering: %#v", prepared)
	}
	if prepared.Chunks[0].Metadata["chunk_content_sha256"] == "" || prepared.Chunks[0].ParentID != prepared.Parents[0].ID {
		t.Fatalf("unexpected prepared hash or parent: chunks=%#v parents=%#v", prepared.Chunks, prepared.Parents)
	}
}

func TestIngestUploadedDocumentsRejectsDuplicateContentInRequest(t *testing.T) {
	uploadStore, err := uploadlocal.New(uploadlocal.Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	files := make([]ports.StoredUpload, 0, 2)
	for _, filename := range []string{"first.txt", "second.txt"} {
		stored, saveErr := uploadStore.Save(context.Background(), ports.SaveUploadRequest{
			Filename: filename,
			MIMEType: "text/plain",
			Content:  strings.NewReader("same uploaded content"),
		})
		if saveErr != nil {
			t.Fatalf("save %s: %v", filename, saveErr)
		}
		files = append(files, stored)
	}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 1,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 100}),
		UploadStore:  uploadStore,
		Embedder:     ingestionEmbedderStub{},
		VectorStore:  &ingestionVectorStoreStub{},
	})
	defer closeIngestionTestService(t, service)

	_, err = service.IngestUploadedDocuments(context.Background(), IngestUploadedDocumentsRequest{Files: files})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "uploaded files[1] duplicates uploaded files[0]") {
		t.Fatalf("expected duplicate upload content error, got %v", err)
	}
}

func TestIngestDocumentsRecordsTaskFailure(t *testing.T) {
	vectorStore := &ingestionVectorStoreStub{upsertError: errors.New("disk full")}
	service := newIngestionTestService(vectorStore, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{ID: "doc-1", Content: "content"}},
	})
	if err != nil {
		t.Fatalf("enqueue document: %v", err)
	}
	failed := waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskFailed)
	if !strings.Contains(failed.Error, "disk full") || failed.ProcessedDocuments != 0 || failed.FinishedAt == nil {
		t.Fatalf("unexpected failed task: %#v", failed)
	}
}

func TestIngestDocumentsReplacesExistingChromemDocument(t *testing.T) {
	vectorStore, err := chromem.New(chromem.Config{Path: t.TempDir()})
	if err != nil {
		t.Fatalf("create chromem store: %v", err)
	}
	defer vectorStore.Close()
	if err := vectorStore.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: 2,
		Metric:     "cosine",
	}); err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
	service := newIngestionTestService(vectorStore, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	first, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{ID: "replace-me", Content: "hello world"}},
	})
	if err != nil {
		t.Fatalf("enqueue first document: %v", err)
	}
	waitForIngestionTask(t, service, first.Task.ID, domain.IngestionTaskCompleted)

	second, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{{ID: "replace-me", Content: "short"}},
	})
	if err != nil {
		t.Fatalf("enqueue replacement document: %v", err)
	}
	waitForIngestionTask(t, service, second.Task.ID, domain.IngestionTaskCompleted)

	searchResult, err := service.Search(context.Background(), SearchRequest{Query: "short", TopK: 10})
	if err != nil {
		t.Fatalf("search replacement document: %v", err)
	}
	if len(searchResult.Hits) != 1 || searchResult.Hits[0].DocumentID != "replace-me" || searchResult.Hits[0].Content != "short" || len(searchResult.Hits[0].Evidence) != 1 {
		t.Fatalf("unexpected replacement hits: %#v", searchResult.Hits)
	}
	hit := searchResult.Hits[0]
	contentHash := sha256.Sum256([]byte("short"))
	if hit.Metadata["source_type"] != "document" || hit.Metadata["content_sha256"] != hex.EncodeToString(contentHash[:]) ||
		hit.Metadata["task_id"] != second.Task.ID || hit.Evidence[0].Start != 0 || hit.Evidence[0].End != 5 {
		t.Fatalf("unexpected persisted source metadata: parent=%#v evidence=%#v", hit.Metadata, hit.Evidence)
	}
}

func TestSearchFiltersStandardRetrievalMetadata(t *testing.T) {
	vectorStore, err := chromem.New(chromem.Config{Path: t.TempDir()})
	if err != nil {
		t.Fatalf("create chromem store: %v", err)
	}
	defer vectorStore.Close()
	if err := vectorStore.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: 2,
		Metric:     "cosine",
	}); err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
	service := newIngestionTestService(vectorStore, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)

	result, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{
		Documents: []domain.Document{
			{
				ID:      "qa-document",
				Content: "alpha",
				Metadata: map[string]any{
					"content_type":      "qa",
					"retrieval_intents": []string{"factoid", "definition"},
				},
			},
			{
				ID:      "book-document",
				Content: "bravo",
				Metadata: map[string]any{
					"content_type":      "book",
					"retrieval_intents": []string{"conceptual"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("enqueue documents: %v", err)
	}
	waitForIngestionTask(t, service, result.Task.ID, domain.IngestionTaskCompleted)

	search, err := service.Search(context.Background(), SearchRequest{
		Query: "question",
		TopK:  10,
		Filter: domain.Filter{
			"content_type":      "qa",
			"retrieval_intents": []string{"factoid"},
			"status":            "active",
		},
	})
	if err != nil {
		t.Fatalf("search routed metadata: %v", err)
	}
	if len(search.Hits) != 1 || search.Hits[0].DocumentID != "qa-document" || search.Hits[0].Metadata["chunk_role"] != "qa_pair" {
		t.Fatalf("unexpected routed search hits: %#v", search.Hits)
	}
}

func TestIngestDocumentsReturnsQueueFull(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	embedder := &blockingIngestionEmbedder{started: started, release: release}
	service := NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 1,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 100}),
		Embedder:     embedder,
		VectorStore:  &ingestionVectorStoreStub{},
	})
	defer closeIngestionTestService(t, service)

	first, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{Documents: []domain.Document{{Content: "first"}}})
	if err != nil {
		t.Fatalf("enqueue first document: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first task did not start")
	}
	if _, err := service.IngestDocuments(context.Background(), IngestDocumentsRequest{Documents: []domain.Document{{Content: "second"}}}); err != nil {
		t.Fatalf("enqueue second document: %v", err)
	}
	_, err = service.IngestDocuments(context.Background(), IngestDocumentsRequest{Documents: []domain.Document{{Content: "third"}}})
	if !errors.Is(err, domain.ErrQueueFull) {
		t.Fatalf("expected queue full error, got %v", err)
	}
	close(release)
	waitForIngestionTask(t, service, first.Task.ID, domain.IngestionTaskCompleted)
}

func TestListIngestionTasksValidatesFilters(t *testing.T) {
	service := newIngestionTestService(&ingestionVectorStoreStub{}, ingestionEmbedderStub{})
	defer closeIngestionTestService(t, service)
	initial, err := service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{Limit: 10})
	if err != nil {
		t.Fatalf("list initial tasks: %v", err)
	}
	if initial.Queue.State != "idle" || initial.Queue.Capacity != 4 || initial.Queue.Workers != 1 {
		t.Fatalf("unexpected queue status: %#v", initial.Queue)
	}

	_, err = service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{Status: "unknown"})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid status error, got %v", err)
	}
	_, err = service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{Limit: maxTaskListLimit + 1})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid limit error, got %v", err)
	}
}

func newIngestionTestService(vectorStore ports.VectorStore, embedder ports.Embedder) *Service {
	return NewService(Dependencies{
		Options: Options{
			DefaultCollection:  "documents",
			IngestionQueueSize: 4,
			IngestionWorkers:   1,
			IngestionTaskLimit: 10,
		},
		Preprocessor: testPreprocessor(),
		Chunker:      plain.New(plain.Config{DefaultSize: 5, DefaultOverlap: 1}),
		Embedder:     embedder,
		VectorStore:  vectorStore,
	})
}

func closeIngestionTestService(t *testing.T, service *Service) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := service.Close(ctx); err != nil {
		t.Fatalf("close service: %v", err)
	}
}

func waitForIngestionTask(t *testing.T, service *Service, taskID string, status domain.IngestionTaskStatus) domain.IngestionTask {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("task %q did not reach status %q", taskID, status)
		case <-ticker.C:
			result, err := service.ListIngestionTasks(context.Background(), ListIngestionTasksRequest{Limit: 100})
			if err != nil {
				t.Fatalf("list tasks: %v", err)
			}
			for _, task := range result.Tasks {
				if task.ID == taskID && task.Status == status {
					return task
				}
			}
		}
	}
}

type ingestionEmbedderStub struct{}

func (ingestionEmbedderStub) Embed(_ context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	result := make([]domain.Embedding, len(inputs))
	for index := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{1, float32(index + 1)}}
	}
	return result, nil
}

func (ingestionEmbedderStub) Model() string { return "test-embedder" }

func (ingestionEmbedderStub) Dimensions() int { return 2 }

type capturingIngestionEmbedder struct {
	mu     sync.Mutex
	inputs []string
}

func (embedder *capturingIngestionEmbedder) Embed(_ context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.mu.Lock()
	embedder.inputs = append([]string(nil), inputs...)
	embedder.mu.Unlock()
	return ingestionEmbedderStub{}.Embed(context.Background(), inputs, ports.EmbedOptions{})
}

func (*capturingIngestionEmbedder) Model() string { return "capturing-embedder" }

func (*capturingIngestionEmbedder) Dimensions() int { return 2 }

func (embedder *capturingIngestionEmbedder) snapshot() []string {
	embedder.mu.Lock()
	defer embedder.mu.Unlock()
	return append([]string(nil), embedder.inputs...)
}

type blockingIngestionEmbedder struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (embedder *blockingIngestionEmbedder) Embed(ctx context.Context, inputs []string, _ ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.once.Do(func() { close(embedder.started) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-embedder.release:
	}
	return ingestionEmbedderStub{}.Embed(ctx, inputs, ports.EmbedOptions{})
}

func (*blockingIngestionEmbedder) Model() string { return "blocking-embedder" }

func (*blockingIngestionEmbedder) Dimensions() int { return 2 }

type blockingUploadedPreprocessor struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (*blockingUploadedPreprocessor) Preprocess(context.Context, domain.Document, domain.PreprocessingOptions) (domain.PreprocessedDocument, error) {
	return domain.PreprocessedDocument{}, errors.New("in-memory preprocessing must not be used for uploaded files")
}

func (preprocessor *blockingUploadedPreprocessor) PreprocessReader(ctx context.Context, document domain.Document, source io.ReaderAt, size int64, _ domain.PreprocessingOptions) (domain.PreprocessedDocument, error) {
	preprocessor.once.Do(func() { close(preprocessor.started) })
	select {
	case <-ctx.Done():
		return domain.PreprocessedDocument{}, ctx.Err()
	case <-preprocessor.release:
	}
	reader := io.NewSectionReader(source, 0, size)
	var content strings.Builder
	buffer := make([]byte, 3)
	for {
		read, err := reader.Read(buffer)
		if read > 0 {
			_, _ = content.Write(buffer[:read])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return domain.PreprocessedDocument{}, err
		}
	}
	value := content.String()
	return domain.PreprocessedDocument{
		Document: document,
		Strategy: "plain",
		Sections: []domain.PreprocessedSection{{Content: value, Metadata: maps.Clone(document.Metadata)}},
	}, nil
}

func testPreprocessor() ports.Preprocessor {
	return preprocessorsmart.New(preprocessorsmart.Config{})
}

type ingestionVectorStoreStub struct {
	mu               sync.Mutex
	collections      []ports.CollectionSpec
	records          []ports.VectorRecord
	deletes          []ports.DeleteSelector
	queries          []ports.VectorQuery
	getQueries       [][]string
	searchHits       []domain.SearchHit
	searchHitsByKind map[ports.VectorRecordKind][]domain.SearchHit
	routedSearchHits []domain.SearchHit
	upsertError      error
}

func (*ingestionVectorStoreStub) Close() error { return nil }

func (store *ingestionVectorStoreStub) EnsureCollection(_ context.Context, specification ports.CollectionSpec) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.collections = append(store.collections, specification)
	return nil
}

func (store *ingestionVectorStoreStub) Upsert(_ context.Context, _ string, records []ports.VectorRecord) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.upsertError != nil {
		return store.upsertError
	}
	store.records = make([]ports.VectorRecord, len(records))
	for index, record := range records {
		store.records[index] = record
		store.records[index].Vector = append([]float32(nil), record.Vector...)
		store.records[index].Metadata = maps.Clone(record.Metadata)
		store.records[index].ParentMetadata = maps.Clone(record.ParentMetadata)
	}
	return nil
}

func (store *ingestionVectorStoreStub) Search(_ context.Context, query ports.VectorQuery) ([]domain.SearchHit, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.queries = append(store.queries, query)
	if len(query.DocumentIDs) > 0 && store.routedSearchHits != nil {
		return append([]domain.SearchHit(nil), store.routedSearchHits...), nil
	}
	if hits, exists := store.searchHitsByKind[query.RecordKind]; exists {
		return append([]domain.SearchHit(nil), hits...), nil
	}
	return append([]domain.SearchHit(nil), store.searchHits...), nil
}

func (store *ingestionVectorStoreStub) Get(_ context.Context, _ string, ids []string) ([]domain.SearchHit, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.getQueries = append(store.getQueries, append([]string(nil), ids...))
	recordsByID := make(map[string]ports.VectorRecord, len(store.records))
	for _, record := range store.records {
		recordsByID[record.ID] = record
	}
	hits := make([]domain.SearchHit, 0, len(ids))
	for _, id := range ids {
		record, exists := recordsByID[id]
		if !exists {
			continue
		}
		hits = append(hits, domain.SearchHit{
			ID:             record.ID,
			DocumentID:     record.DocumentID,
			ChunkID:        record.ChunkID,
			ParentID:       record.ParentID,
			Content:        record.Content,
			Metadata:       maps.Clone(record.Metadata),
			RecordKind:     string(record.Kind),
			ParentContent:  record.ParentContent,
			ParentMetadata: maps.Clone(record.ParentMetadata),
		})
		if hits[len(hits)-1].Metadata != nil {
			hits[len(hits)-1].URI, _ = hits[len(hits)-1].Metadata["uri"].(string)
		}
	}
	return hits, nil
}

func (*ingestionVectorStoreStub) List(context.Context, ports.VectorListQuery) (ports.VectorRecordPage, error) {
	return ports.VectorRecordPage{Records: []ports.VectorRecord{}}, nil
}

func (store *ingestionVectorStoreStub) Delete(_ context.Context, selector ports.DeleteSelector) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	selector.IDs = append([]string(nil), selector.IDs...)
	selector.DocumentIDs = append([]string(nil), selector.DocumentIDs...)
	store.deletes = append(store.deletes, selector)
	return nil
}

func (*ingestionVectorStoreStub) Ping(context.Context) error { return nil }

func (*ingestionVectorStoreStub) Stats(context.Context, string) (ports.VectorStoreStats, error) {
	return ports.VectorStoreStats{}, nil
}

func (store *ingestionVectorStoreStub) snapshot() ([]ports.VectorRecord, []ports.DeleteSelector) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return append([]ports.VectorRecord(nil), store.records...), append([]ports.DeleteSelector(nil), store.deletes...)
}

func (store *ingestionVectorStoreStub) collectionSnapshot() []ports.CollectionSpec {
	store.mu.Lock()
	defer store.mu.Unlock()
	return append([]ports.CollectionSpec(nil), store.collections...)
}

func recordsOfKind(records []ports.VectorRecord, kind ports.VectorRecordKind) []ports.VectorRecord {
	result := make([]ports.VectorRecord, 0)
	for _, record := range records {
		if record.Kind == kind {
			result = append(result, record)
		}
	}
	return result
}

func parentCarrierRecords(records []ports.VectorRecord) []ports.VectorRecord {
	result := make([]ports.VectorRecord, 0)
	for _, record := range records {
		if record.Kind == ports.VectorRecordChild && record.ID == record.ParentID && record.ParentContent != "" {
			result = append(result, record)
		}
	}
	return result
}

var _ io.Closer = (*ingestionVectorStoreStub)(nil)

type ingestionLexicalIndexStub struct {
	mu           sync.Mutex
	records      []ports.LexicalRecord
	deletes      []ports.DeleteSelector
	replacements lexicalReplacementSnapshot
	replaceError error
}

type lexicalReplacementSnapshot struct {
	calls       int
	collection  string
	documentIDs []string
	records     []ports.LexicalRecord
}

func (*ingestionLexicalIndexStub) Close() error { return nil }

func (index *ingestionLexicalIndexStub) Upsert(_ context.Context, _ string, records []ports.LexicalRecord) error {
	index.mu.Lock()
	defer index.mu.Unlock()
	index.records = make([]ports.LexicalRecord, len(records))
	for recordIndex, record := range records {
		index.records[recordIndex] = record
		index.records[recordIndex].Metadata = maps.Clone(record.Metadata)
	}
	return nil
}

func (index *ingestionLexicalIndexStub) Replace(_ context.Context, collection string, documentIDs []string, records []ports.LexicalRecord) error {
	index.mu.Lock()
	defer index.mu.Unlock()
	index.replacements.calls++
	index.replacements.collection = collection
	index.replacements.documentIDs = append([]string(nil), documentIDs...)
	index.replacements.records = cloneLexicalRecords(records)
	return index.replaceError
}

func (*ingestionLexicalIndexStub) Search(context.Context, ports.LexicalQuery) ([]domain.SearchHit, error) {
	return []domain.SearchHit{}, nil
}

func (index *ingestionLexicalIndexStub) Delete(_ context.Context, selector ports.DeleteSelector) error {
	index.mu.Lock()
	defer index.mu.Unlock()
	selector.IDs = append([]string(nil), selector.IDs...)
	selector.DocumentIDs = append([]string(nil), selector.DocumentIDs...)
	index.deletes = append(index.deletes, selector)
	return nil
}

func (*ingestionLexicalIndexStub) Ping(context.Context) error { return nil }

func (index *ingestionLexicalIndexStub) replacementSnapshot() lexicalReplacementSnapshot {
	index.mu.Lock()
	defer index.mu.Unlock()
	return lexicalReplacementSnapshot{
		calls:       index.replacements.calls,
		collection:  index.replacements.collection,
		documentIDs: append([]string(nil), index.replacements.documentIDs...),
		records:     cloneLexicalRecords(index.replacements.records),
	}
}

func cloneLexicalRecords(records []ports.LexicalRecord) []ports.LexicalRecord {
	cloned := make([]ports.LexicalRecord, len(records))
	for index, record := range records {
		cloned[index] = record
		cloned[index].Metadata = maps.Clone(record.Metadata)
	}
	return cloned
}
