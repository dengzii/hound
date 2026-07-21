package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/chunkquality"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	defaultTaskListLimit = 100
	maxTaskListLimit     = 500
)

type preparedIngestionDocument struct {
	ID       string                     `json:"id"`
	Document domain.Document            `json:"document"`
	Parents  []domain.ParentChunk       `json:"parents,omitempty"`
	Chunks   []domain.Chunk             `json:"chunks,omitempty"`
	Uploaded *uploadedIngestionDocument `json:"uploaded,omitempty"`
}

type uploadedIngestionDocument struct {
	File          ports.StoredUpload          `json:"file"`
	Document      domain.Document             `json:"document"`
	Preprocessing domain.PreprocessingOptions `json:"preprocessing"`
	Chunking      domain.ChunkingOptions      `json:"chunking"`
}

func (service *Service) RecoverIngestionTasks(ctx context.Context) (int, error) {
	return service.ingestion.Recover(ctx)
}

func (service *Service) IngestDocuments(ctx context.Context, request IngestDocumentsRequest) (IngestDocumentsResult, error) {
	collection, documents, titles, err := service.prepareIngestionDocuments(ctx, request)
	if err != nil {
		return IngestDocumentsResult{}, err
	}
	task, err := service.ingestion.Enqueue(ctx, ingestionJob{
		Collection: collection,
		Documents:  documents,
	}, titles)
	if err != nil {
		return IngestDocumentsResult{}, err
	}
	return IngestDocumentsResult{Task: task}, nil
}

func (service *Service) IngestUploadedDocuments(ctx context.Context, request IngestUploadedDocumentsRequest) (result IngestDocumentsResult, resultErr error) {
	keepFiles := false
	defer func() {
		if keepFiles {
			return
		}
		resultErr = errors.Join(resultErr, service.deleteStoredUploads(request.Files))
	}()

	collection, documents, titles, err := service.prepareUploadedDocuments(ctx, request)
	if err != nil {
		return IngestDocumentsResult{}, err
	}
	task, err := service.ingestion.Enqueue(ctx, ingestionJob{
		Collection: collection,
		Documents:  documents,
	}, titles)
	if err != nil {
		return IngestDocumentsResult{}, err
	}
	keepFiles = true
	return IngestDocumentsResult{Task: task}, nil
}

func (service *Service) ListIngestionTasks(ctx context.Context, request ListIngestionTasksRequest) (ListIngestionTasksResult, error) {
	if err := ctx.Err(); err != nil {
		return ListIngestionTasksResult{}, err
	}
	if !validIngestionTaskStatus(request.Status) {
		return ListIngestionTasksResult{}, fmt.Errorf("%w: unsupported task status %q", domain.ErrInvalidArgument, request.Status)
	}
	limit := request.Limit
	if limit == 0 {
		limit = defaultTaskListLimit
	}
	if limit < 1 || limit > maxTaskListLimit {
		return ListIngestionTasksResult{}, fmt.Errorf("%w: task limit must be between 1 and %d", domain.ErrInvalidArgument, maxTaskListLimit)
	}
	tasks, total, err := service.ingestion.List(ctx, request.Status, limit)
	if err != nil {
		return ListIngestionTasksResult{}, fmt.Errorf("list ingestion tasks: %w", err)
	}
	queueStatus, err := service.ingestion.Status(ctx)
	if err != nil {
		return ListIngestionTasksResult{}, fmt.Errorf("read ingestion queue status: %w", err)
	}
	return ListIngestionTasksResult{Tasks: tasks, Total: total, Queue: queueStatus}, nil
}

func (service *Service) prepareIngestionDocuments(ctx context.Context, request IngestDocumentsRequest) (string, []preparedIngestionDocument, []string, error) {
	if len(request.Documents) == 0 {
		return "", nil, nil, fmt.Errorf("%w: documents must contain at least one item", domain.ErrInvalidArgument)
	}
	profile, hasProfile, err := resolveIngestionDocumentProfile(request.DocumentType)
	if err != nil {
		return "", nil, nil, err
	}
	collection, err := resolveIngestionCollection(request.Collection, service.options.DefaultCollection, profile, hasProfile)
	if err != nil {
		return "", nil, nil, err
	}
	preprocessing, chunking, err := applyIngestionProfileOptions(request.Preprocessing, request.Chunking, profile, hasProfile)
	if err != nil {
		return "", nil, nil, err
	}
	if service.chunker == nil {
		return "", nil, nil, fmt.Errorf("%w: document chunking", domain.ErrUnavailable)
	}
	if service.preprocessor == nil {
		return "", nil, nil, fmt.Errorf("%w: document preprocessing", domain.ErrUnavailable)
	}
	if service.embedder == nil {
		return "", nil, nil, fmt.Errorf("%w: embedding", domain.ErrUnavailable)
	}
	if service.vectorStore == nil {
		return "", nil, nil, fmt.Errorf("%w: vector storage", domain.ErrUnavailable)
	}

	documents := make([]preparedIngestionDocument, 0, len(request.Documents))
	titles := make([]string, 0, len(request.Documents))
	seenDocumentIDs := make(map[string]struct{}, len(request.Documents))
	seenContentHashes := make(map[string]int, len(request.Documents))
	hasTitle := false
	for index, input := range request.Documents {
		if err := ctx.Err(); err != nil {
			return "", nil, nil, err
		}
		document := cloneDocument(input)
		document.ID = strings.TrimSpace(document.ID)
		document.URI = strings.TrimSpace(document.URI)
		document.Title = strings.TrimSpace(document.Title)
		document.MIMEType = strings.TrimSpace(document.MIMEType)
		if err := applyIngestionDocumentProfile(&document, profile, hasProfile); err != nil {
			return "", nil, nil, fmt.Errorf("documents[%d]: %w", index, err)
		}
		if err := normalizeDocumentSource(&document); err != nil {
			return "", nil, nil, fmt.Errorf("%w: documents[%d].source: %v", domain.ErrInvalidArgument, index, err)
		}
		if document.ID == "" {
			document.ID = deterministicDocumentID(document)
		}
		if _, exists := seenDocumentIDs[document.ID]; exists {
			return "", nil, nil, fmt.Errorf("%w: documents[%d].id %q is duplicated", domain.ErrInvalidArgument, index, document.ID)
		}
		seenDocumentIDs[document.ID] = struct{}{}
		contentHash := document.Source.ContentSHA256
		if firstIndex, exists := seenContentHashes[contentHash]; exists {
			return "", nil, nil, fmt.Errorf(
				"%w: documents[%d].content duplicates documents[%d].content (sha256:%s)",
				domain.ErrInvalidArgument, index, firstIndex, contentHash,
			)
		}
		seenContentHashes[contentHash] = index
		normalizedMetadata, err := normalizedDocumentMetadata(document)
		if err != nil {
			return "", nil, nil, fmt.Errorf("%w: documents[%d].metadata: %v", domain.ErrInvalidArgument, index, err)
		}
		document.Metadata = normalizedMetadata
		if _, err := json.Marshal(document.Metadata); err != nil {
			return "", nil, nil, fmt.Errorf("%w: documents[%d].metadata is not JSON-compatible: %v", domain.ErrInvalidArgument, index, err)
		}

		preprocessed, err := service.preprocessor.Preprocess(ctx, document, preprocessing)
		if err != nil {
			return "", nil, nil, fmt.Errorf("preprocess document %q: %w", document.ID, err)
		}
		document = preprocessed.Document
		chunks, err := service.chunker.Chunk(ctx, preprocessed, chunking)
		if err != nil {
			return "", nil, nil, fmt.Errorf("chunk document %q: %w", document.ID, err)
		}
		prepared, err := prepareChunkedDocument(collection, document, chunks)
		if err != nil {
			return "", nil, nil, err
		}
		documents = append(documents, prepared)
		titles = append(titles, document.Title)
		hasTitle = hasTitle || document.Title != ""
	}
	if !hasTitle {
		titles = nil
	}
	if err := service.ensureIngestionCollection(ctx, collection); err != nil {
		return "", nil, nil, err
	}
	return collection, documents, titles, nil
}

func (service *Service) prepareUploadedDocuments(ctx context.Context, request IngestUploadedDocumentsRequest) (string, []preparedIngestionDocument, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, nil, err
	}
	if len(request.Files) == 0 {
		return "", nil, nil, fmt.Errorf("%w: uploaded files must contain at least one item", domain.ErrInvalidArgument)
	}
	profile, hasProfile, err := resolveIngestionDocumentProfile(request.DocumentType)
	if err != nil {
		return "", nil, nil, err
	}
	collection, err := resolveIngestionCollection(request.Collection, service.options.DefaultCollection, profile, hasProfile)
	if err != nil {
		return "", nil, nil, err
	}
	preprocessing, chunking, err := applyIngestionProfileOptions(request.Preprocessing, request.Chunking, profile, hasProfile)
	if err != nil {
		return "", nil, nil, err
	}
	if service.uploadStore == nil {
		return "", nil, nil, fmt.Errorf("%w: upload storage", domain.ErrUnavailable)
	}
	if service.chunker == nil {
		return "", nil, nil, fmt.Errorf("%w: document chunking", domain.ErrUnavailable)
	}
	if service.preprocessor == nil {
		return "", nil, nil, fmt.Errorf("%w: document preprocessing", domain.ErrUnavailable)
	}
	if service.embedder == nil {
		return "", nil, nil, fmt.Errorf("%w: embedding", domain.ErrUnavailable)
	}
	if service.vectorStore == nil {
		return "", nil, nil, fmt.Errorf("%w: vector storage", domain.ErrUnavailable)
	}
	if _, err := json.Marshal(request.Metadata); err != nil {
		return "", nil, nil, fmt.Errorf("%w: upload metadata is not JSON-compatible: %v", domain.ErrInvalidArgument, err)
	}

	documents := make([]preparedIngestionDocument, 0, len(request.Files))
	titles := make([]string, 0, len(request.Files))
	seenDocumentIDs := make(map[string]struct{}, len(request.Files))
	seenContentHashes := make(map[string]int, len(request.Files))
	for index, file := range request.Files {
		if err := ctx.Err(); err != nil {
			return "", nil, nil, err
		}
		file.Key = strings.TrimSpace(file.Key)
		file.Filename = strings.TrimSpace(file.Filename)
		file.MIMEType = strings.TrimSpace(file.MIMEType)
		file.ContentSHA256 = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(file.ContentSHA256), "sha256:"))
		if file.Key == "" || file.Filename == "" {
			return "", nil, nil, fmt.Errorf("%w: uploaded files[%d] is missing its storage key or filename", domain.ErrInvalidArgument, index)
		}
		if file.Size <= 0 {
			return "", nil, nil, fmt.Errorf("%w: uploaded file %q must not be empty", domain.ErrInvalidArgument, file.Filename)
		}
		decodedHash, err := hex.DecodeString(file.ContentSHA256)
		if err != nil || len(decodedHash) != sha256.Size {
			return "", nil, nil, fmt.Errorf("%w: uploaded file %q has an invalid content hash", domain.ErrInvalidArgument, file.Filename)
		}

		source := cloneDocumentSource(request.Source)
		source.Type = strings.TrimSpace(source.Type)
		if source.Type == "" {
			source.Type = "upload"
		}
		source.URI = strings.TrimSpace(source.URI)
		source.Path = strings.TrimSpace(source.Path)
		if source.Path == "" {
			source.Path = file.Filename
		}
		source.Filename = file.Filename
		fileSize := file.Size
		source.FileSize = &fileSize
		source.ContentSHA256 = file.ContentSHA256
		source.Section = strings.TrimSpace(source.Section)
		if source.Page != nil && *source.Page <= 0 {
			return "", nil, nil, fmt.Errorf("%w: uploaded files[%d].source.page must be greater than zero", domain.ErrInvalidArgument, index)
		}

		document := domain.Document{
			URI:      source.URI,
			Title:    file.Filename,
			MIMEType: file.MIMEType,
			Source:   &source,
			Metadata: maps.Clone(request.Metadata),
		}
		if err := applyIngestionDocumentProfile(&document, profile, hasProfile); err != nil {
			return "", nil, nil, fmt.Errorf("uploaded files[%d]: %w", index, err)
		}
		document.ID = deterministicUploadedDocumentID(document)
		if _, exists := seenDocumentIDs[document.ID]; exists {
			return "", nil, nil, fmt.Errorf("%w: uploaded files[%d] resolves to duplicate document ID %q", domain.ErrInvalidArgument, index, document.ID)
		}
		seenDocumentIDs[document.ID] = struct{}{}
		if firstIndex, exists := seenContentHashes[file.ContentSHA256]; exists {
			return "", nil, nil, fmt.Errorf(
				"%w: uploaded files[%d] duplicates uploaded files[%d] (sha256:%s)",
				domain.ErrInvalidArgument, index, firstIndex, file.ContentSHA256,
			)
		}
		seenContentHashes[file.ContentSHA256] = index
		normalizedMetadata, err := normalizedDocumentMetadata(document)
		if err != nil {
			return "", nil, nil, fmt.Errorf("%w: uploaded files[%d].metadata: %v", domain.ErrInvalidArgument, index, err)
		}
		document.Metadata = normalizedMetadata
		if _, err := json.Marshal(document.Metadata); err != nil {
			return "", nil, nil, fmt.Errorf("%w: uploaded files[%d].metadata is not JSON-compatible: %v", domain.ErrInvalidArgument, index, err)
		}
		uploaded := &uploadedIngestionDocument{
			File:          file,
			Document:      document,
			Preprocessing: preprocessing,
			Chunking:      chunking,
		}
		documents = append(documents, preparedIngestionDocument{ID: document.ID, Document: document, Uploaded: uploaded})
		titles = append(titles, document.Title)
	}
	if err := service.ensureIngestionCollection(ctx, collection); err != nil {
		return "", nil, nil, err
	}
	return collection, documents, titles, nil
}

func prepareChunkedDocument(collection string, document domain.Document, chunks []domain.Chunk) (preparedIngestionDocument, error) {
	chunks = chunkquality.Filter(chunks, true).Chunks
	preparedParents := make([]domain.ParentChunk, 0)
	preparedChunks := make([]domain.Chunk, 0, len(chunks))
	parentIndexes := make(map[*domain.ParentChunk]int)
	for _, chunk := range chunks {
		if strings.TrimSpace(chunk.Content) == "" {
			continue
		}
		parent := chunk.Parent
		if parent == nil {
			parent = &domain.ParentChunk{
				Content:  chunk.Content,
				Position: len(preparedParents),
				Start:    chunk.Start,
				End:      chunk.End,
				Metadata: maps.Clone(chunk.Metadata),
			}
		}
		parentIndex, exists := parentIndexes[parent]
		if !exists {
			parentIndex = len(preparedParents)
			preparedParent := *parent
			if strings.TrimSpace(preparedParent.Content) == "" {
				return preparedIngestionDocument{}, fmt.Errorf("%w: document %q produced an empty parent chunk", domain.ErrInvalidArgument, document.ID)
			}
			if preparedParent.End <= preparedParent.Start {
				preparedParent.Start = chunk.Start
				preparedParent.End = chunk.End
			}
			preparedParent.ID = deterministicChunkID(document.ID, len(preparedChunks))
			preparedParent.DocumentID = document.ID
			preparedParent.Collection = collection
			preparedParent.Position = parentIndex
			preparedParent.Metadata = maps.Clone(preparedParent.Metadata)
			if preparedParent.Metadata == nil {
				preparedParent.Metadata = make(map[string]any, 3)
			}
			preparedParent.Metadata["parent_index"] = parentIndex
			preparedParent.Metadata["parent_start_char"] = preparedParent.Start
			preparedParent.Metadata["parent_end_char"] = preparedParent.End
			preparedParents = append(preparedParents, preparedParent)
			parentIndexes[parent] = parentIndex
		}
		position := len(preparedChunks)
		chunk.ID = deterministicChunkID(document.ID, position)
		chunk.DocumentID = document.ID
		chunk.Collection = collection
		chunk.Position = position
		chunk.ParentID = preparedParents[parentIndex].ID
		chunk.Parent = nil
		chunk.Metadata = maps.Clone(chunk.Metadata)
		if chunk.Metadata == nil {
			chunk.Metadata = make(map[string]any, 4)
		}
		chunk.Metadata["parent_id"] = chunk.ParentID
		chunk.Metadata["parent_index"] = parentIndex
		chunk.Metadata["parent_start_char"] = preparedParents[parentIndex].Start
		chunk.Metadata["parent_end_char"] = preparedParents[parentIndex].End
		preparedChunks = append(preparedChunks, chunk)
	}
	if len(preparedChunks) == 0 {
		return preparedIngestionDocument{}, fmt.Errorf("%w: document %q produced no non-empty chunks", domain.ErrInvalidArgument, document.ID)
	}
	return preparedIngestionDocument{ID: document.ID, Document: cloneDocument(document), Parents: preparedParents, Chunks: preparedChunks}, nil
}

func (service *Service) prepareUploadedIngestionDocument(ctx context.Context, collection string, uploaded *uploadedIngestionDocument) (preparedIngestionDocument, error) {
	file, err := service.uploadStore.Open(ctx, uploaded.File.Key)
	if err != nil {
		return preparedIngestionDocument{}, fmt.Errorf("open uploaded document %q: %w", uploaded.File.Filename, err)
	}
	preprocessed, preprocessErr := service.preprocessor.PreprocessReader(ctx, uploaded.Document, file, uploaded.File.Size, uploaded.Preprocessing)
	closeErr := file.Close()
	if err := errors.Join(preprocessErr, closeErr); err != nil {
		return preparedIngestionDocument{}, fmt.Errorf("preprocess uploaded document %q: %w", uploaded.Document.ID, err)
	}
	chunks, err := service.chunker.Chunk(ctx, preprocessed, uploaded.Chunking)
	if err != nil {
		return preparedIngestionDocument{}, fmt.Errorf("chunk uploaded document %q: %w", uploaded.Document.ID, err)
	}
	return prepareChunkedDocument(collection, preprocessed.Document, chunks)
}

func (service *Service) ensureIngestionCollection(ctx context.Context, collection string) error {
	if _, exists := service.collections.Load(collection); exists {
		return nil
	}
	dimensions := service.options.EmbeddingDimensions
	if service.embedder != nil && service.embedder.Dimensions() > 0 {
		dimensions = service.embedder.Dimensions()
	}
	if dimensions <= 0 {
		return fmt.Errorf("%w: embedding dimensions are required to prepare collection %q", domain.ErrUnavailable, collection)
	}
	metric := strings.ToLower(strings.TrimSpace(service.options.VectorMetric))
	if metric == "" {
		metric = "cosine"
	}
	if err := service.vectorStore.EnsureCollection(ctx, ports.CollectionSpec{
		Name:       collection,
		Dimensions: dimensions,
		Metric:     metric,
	}); err != nil {
		return fmt.Errorf("prepare vector collection %q: %w", collection, err)
	}
	service.collections.Store(collection, struct{}{})
	return nil
}

func preprocessingOptions(options domain.PreprocessingOptions, chunking domain.ChunkingOptions) domain.PreprocessingOptions {
	if strings.TrimSpace(options.Strategy) == "" {
		options.Strategy = chunking.Strategy
	}
	return options
}

func (service *Service) deleteStoredUploads(files []ports.StoredUpload) error {
	if service.uploadStore == nil {
		return nil
	}
	var result error
	for _, file := range files {
		if strings.TrimSpace(file.Key) == "" {
			continue
		}
		result = errors.Join(result, service.uploadStore.Delete(context.Background(), file.Key))
	}
	return result
}

func (service *Service) processIngestionJob(ctx context.Context, job ingestionJob, reportProgress func(ingestionProgress) error) error {
	documentIDs := make([]string, 0, len(job.Documents))
	lexicalRecords := make([]ports.LexicalRecord, 0)
	progressUpdates := make([]ingestionProgress, 0, len(job.Documents))
	for _, queuedDocument := range job.Documents {
		document := queuedDocument
		if queuedDocument.Uploaded != nil {
			var err error
			document, err = service.prepareUploadedIngestionDocument(ctx, job.Collection, queuedDocument.Uploaded)
			if err != nil {
				return err
			}
		}
		summaries := buildSummaries(ctx, document, service.options.Summary, service.summarizer)
		addSummarySourceHash(summaries, document)
		inputs := make([]string, len(document.Chunks)+len(summaries))
		for index, chunk := range document.Chunks {
			inputs[index] = contextualizedChunkContent(document, chunk)
		}
		for index, summary := range summaries {
			inputs[len(document.Chunks)+index] = summary.Content
		}
		embeddingResult, err := service.Embed(ctx, EmbeddingRequest{
			Inputs:  inputs,
			Purpose: domain.EmbeddingPurposeDocument,
		})
		if err != nil {
			return fmt.Errorf("embed document %q: %w", document.ID, err)
		}

		ingestedAt := time.Now().UTC().Format(time.RFC3339Nano)
		parents := make(map[string]domain.ParentChunk, len(document.Parents))
		for _, parent := range document.Parents {
			parents[parent.ID] = parent
		}
		vectorRecords := make([]ports.VectorRecord, 0, len(summaries)+len(document.Chunks))
		documentLexicalRecords := make([]ports.LexicalRecord, len(document.Chunks))
		for index, summary := range summaries {
			metadata := maps.Clone(summary.Metadata)
			metadata["task_id"] = job.TaskID
			metadata["ingested_at"] = ingestedAt
			metadata["summary_generated_at"] = ingestedAt
			vectorRecords = append(vectorRecords, ports.VectorRecord{
				ID:         summary.ID,
				DocumentID: document.ID,
				ParentID:   summary.ParentID,
				Kind:       ports.VectorRecordSummary,
				Vector:     embeddingResult.Embeddings[len(document.Chunks)+index].Vector,
				Content:    summary.Content,
				Metadata:   metadata,
			})
		}
		for index, chunk := range document.Chunks {
			metadata := maps.Clone(chunk.Metadata)
			if metadata == nil {
				metadata = make(map[string]any, 5)
			}
			metadata["task_id"] = job.TaskID
			metadata["chunk_index"] = chunk.Position
			metadata["start_char"] = chunk.Start
			metadata["end_char"] = chunk.End
			metadata["ingested_at"] = ingestedAt
			record := ports.VectorRecord{
				ID:         chunk.ID,
				DocumentID: document.ID,
				ChunkID:    chunk.ID,
				ParentID:   chunk.ParentID,
				Kind:       ports.VectorRecordChild,
				Vector:     embeddingResult.Embeddings[index].Vector,
				Content:    chunk.Content,
				Metadata:   metadata,
			}
			if chunk.ID == chunk.ParentID {
				parent, exists := parents[chunk.ParentID]
				if !exists {
					return fmt.Errorf("parent chunk %q is missing for document %q", chunk.ParentID, document.ID)
				}
				parentMetadata := maps.Clone(parent.Metadata)
				if parentMetadata == nil {
					parentMetadata = make(map[string]any, 2)
				}
				parentMetadata["task_id"] = job.TaskID
				parentMetadata["ingested_at"] = ingestedAt
				record.ParentContent = parent.Content
				record.ParentMetadata = parentMetadata
			}
			vectorRecords = append(vectorRecords, record)
			documentLexicalRecords[index] = ports.LexicalRecord{
				ID:         chunk.ID,
				DocumentID: document.ID,
				ChunkID:    chunk.ID,
				ParentID:   chunk.ParentID,
				Content:    chunk.Content,
				Metadata:   maps.Clone(metadata),
			}
		}

		selector := ports.DeleteSelector{Collection: job.Collection, DocumentIDs: []string{document.ID}}
		if err := service.vectorStore.Delete(ctx, selector); err != nil {
			return fmt.Errorf("replace vector records for document %q: %w", document.ID, err)
		}
		if err := service.vectorStore.Upsert(ctx, job.Collection, vectorRecords); err != nil {
			return fmt.Errorf("store vector records for document %q: %w", document.ID, err)
		}
		documentIDs = append(documentIDs, document.ID)
		lexicalRecords = append(lexicalRecords, documentLexicalRecords...)
		progressUpdates = append(progressUpdates, ingestionProgress{
			ProcessedDocuments: 1,
			CreatedSummaries:   len(summaries),
			CreatedParents:     len(document.Parents),
			CreatedChunks:      len(document.Chunks),
		})
	}
	if service.lexicalIndex != nil {
		if err := service.lexicalIndex.Replace(ctx, job.Collection, documentIDs, lexicalRecords); err != nil {
			return fmt.Errorf("replace lexical records for ingestion task %q: %w", job.TaskID, err)
		}
	}
	for _, progress := range progressUpdates {
		if err := reportProgress(progress); err != nil {
			return fmt.Errorf("persist ingestion progress: %w", err)
		}
	}
	return nil
}

func cloneDocument(document domain.Document) domain.Document {
	result := document
	result.Metadata = maps.Clone(document.Metadata)
	if document.Source != nil {
		source := cloneDocumentSource(*document.Source)
		result.Source = &source
	}
	return result
}

func cloneDocumentSource(source domain.DocumentSource) domain.DocumentSource {
	if source.FileSize != nil {
		fileSize := *source.FileSize
		source.FileSize = &fileSize
	}
	if source.Page != nil {
		page := *source.Page
		source.Page = &page
	}
	return source
}

func normalizeDocumentSource(document *domain.Document) error {
	source := domain.DocumentSource{}
	if document.Source != nil {
		source = *document.Source
	}
	source.Type = strings.TrimSpace(source.Type)
	source.URI = strings.TrimSpace(source.URI)
	source.Path = strings.TrimSpace(source.Path)
	source.Filename = strings.TrimSpace(source.Filename)
	source.ContentSHA256 = strings.ToLower(strings.TrimSpace(source.ContentSHA256))
	source.Section = strings.TrimSpace(source.Section)
	if source.Type == "" {
		source.Type = "document"
	}
	if source.URI == "" {
		source.URI = document.URI
	} else if document.URI == "" {
		document.URI = source.URI
	}
	if source.FileSize != nil && *source.FileSize < 0 {
		return fmt.Errorf("file_size must not be negative")
	}
	if source.Page != nil && *source.Page <= 0 {
		return fmt.Errorf("page must be greater than zero")
	}

	contentHash := sha256.Sum256([]byte(document.Content))
	computedHash := hex.EncodeToString(contentHash[:])
	providedHash := strings.TrimPrefix(source.ContentSHA256, "sha256:")
	if providedHash != "" {
		decoded, err := hex.DecodeString(providedHash)
		if err != nil || len(decoded) != sha256.Size {
			return fmt.Errorf("content_sha256 must be a 64-character hexadecimal SHA-256 value")
		}
		if providedHash != computedHash {
			return fmt.Errorf("content_sha256 does not match document content")
		}
	}
	source.ContentSHA256 = computedHash
	document.Source = &source
	return nil
}

func normalizedDocumentMetadata(document domain.Document) (map[string]any, error) {
	metadata, err := domain.NormalizeDocumentMetadata(document.Metadata)
	if err != nil {
		return nil, err
	}
	if document.URI != "" {
		metadata["uri"] = document.URI
	}
	if document.Title != "" {
		metadata["title"] = document.Title
	}
	if document.MIMEType != "" {
		metadata["mime_type"] = document.MIMEType
	}
	if document.Source != nil {
		metadata["source_type"] = document.Source.Type
		if document.Source.URI != "" {
			metadata["source_uri"] = document.Source.URI
		}
		if document.Source.Path != "" {
			metadata["source_path"] = document.Source.Path
		}
		if document.Source.Filename != "" {
			metadata["filename"] = document.Source.Filename
		}
		if document.Source.FileSize != nil {
			metadata["file_size"] = *document.Source.FileSize
		}
		metadata["content_sha256"] = document.Source.ContentSHA256
		if document.Source.Page != nil {
			metadata["page"] = *document.Source.Page
		}
		if document.Source.Section != "" {
			metadata["section"] = document.Source.Section
		}
	}
	return metadata, nil
}

func deterministicDocumentID(document domain.Document) string {
	hash := sha256.New()
	fields := []string{document.URI, document.Title, document.MIMEType}
	if document.Source != nil {
		fields = append(fields,
			document.Source.Type,
			document.Source.URI,
			document.Source.Path,
			document.Source.Filename,
			document.Source.Section,
		)
		if document.Source.FileSize != nil {
			fields = append(fields, strconv.FormatInt(*document.Source.FileSize, 10))
		}
		if document.Source.Page != nil {
			fields = append(fields, strconv.Itoa(*document.Source.Page))
		}
	}
	fields = append(fields, document.Content)
	for _, field := range fields {
		_, _ = hash.Write([]byte(field))
		_, _ = hash.Write([]byte{0})
	}
	return "doc-" + hex.EncodeToString(hash.Sum(nil)[:16])
}

func deterministicUploadedDocumentID(document domain.Document) string {
	hash := sha256.New()
	fields := []string{document.URI, document.Title, document.MIMEType}
	if document.Source != nil {
		fields = append(fields,
			document.Source.Type,
			document.Source.URI,
			document.Source.Path,
			document.Source.Filename,
			document.Source.Section,
			document.Source.ContentSHA256,
		)
		if document.Source.FileSize != nil {
			fields = append(fields, strconv.FormatInt(*document.Source.FileSize, 10))
		}
		if document.Source.Page != nil {
			fields = append(fields, strconv.Itoa(*document.Source.Page))
		}
	}
	for _, field := range fields {
		_, _ = hash.Write([]byte(field))
		_, _ = hash.Write([]byte{0})
	}
	return "doc-" + hex.EncodeToString(hash.Sum(nil)[:16])
}

func deterministicChunkID(documentID string, position int) string {
	hash := sha256.Sum256([]byte(documentID + "\x00" + strconv.Itoa(position)))
	return "chunk-" + hex.EncodeToString(hash[:16])
}

func deterministicParentID(documentID string, position int) string {
	hash := sha256.Sum256([]byte(documentID + "\x00parent\x00" + strconv.Itoa(position)))
	return "parent-" + hex.EncodeToString(hash[:16])
}

func validIngestionTaskStatus(status domain.IngestionTaskStatus) bool {
	switch status {
	case "", domain.IngestionTaskQueued, domain.IngestionTaskRunning, domain.IngestionTaskCompleted, domain.IngestionTaskFailed:
		return true
	default:
		return false
	}
}
