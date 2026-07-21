package application

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	defaultDatabaseRecordLimit = 20
	maxDatabaseRecordLimit     = 100
	maxDatabaseCursorLength    = 1024
)

func (service *Service) ListCollections(ctx context.Context) (ListCollectionsResult, error) {
	if err := ctx.Err(); err != nil {
		return ListCollectionsResult{}, err
	}
	lister, ok := service.vectorStore.(ports.VectorCollectionLister)
	if !ok {
		return ListCollectionsResult{}, fmt.Errorf("%w: vector database collections", domain.ErrUnavailable)
	}
	values, err := lister.Collections(ctx)
	if err != nil {
		return ListCollectionsResult{}, fmt.Errorf("list vector database collections: %w", err)
	}
	seen := make(map[string]struct{}, len(values))
	collections := make([]string, 0, len(values))
	for _, value := range values {
		name := strings.TrimSpace(value)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		collections = append(collections, name)
	}
	sort.Strings(collections)
	return ListCollectionsResult{
		DefaultCollection: strings.TrimSpace(service.options.DefaultCollection),
		Collections:       collections,
	}, nil
}

func (service *Service) DatabaseStatus(ctx context.Context, request DatabaseStatusRequest) (DatabaseStatusResult, error) {
	collection := strings.TrimSpace(request.Collection)
	if collection == "" {
		collection = strings.TrimSpace(service.options.DefaultCollection)
	}
	result := DatabaseStatusResult{
		Status:     "unavailable",
		Driver:     service.options.VectorDriver,
		Collection: collection,
		Metric:     service.options.VectorMetric,
		Dimensions: service.options.EmbeddingDimensions,
		CheckedAt:  time.Now().UTC(),
	}
	if service.vectorStore == nil {
		result.Detail = "vector store is not configured"
		return result, nil
	}
	if err := service.vectorStore.Ping(ctx); err != nil {
		result.Detail = err.Error()
		return result, nil
	}
	stats, err := service.vectorStore.Stats(ctx, collection)
	if err != nil {
		result.Status = "degraded"
		result.Detail = err.Error()
		return result, nil
	}
	result.Status = "healthy"
	if stats.Status != "" && !strings.EqualFold(stats.Status, "green") && !strings.EqualFold(stats.Status, "healthy") {
		result.Status = "degraded"
		result.Detail = "vector store status: " + stats.Status
	}
	result.PointsCount = stats.PointsCount
	result.IndexedVectorsCount = stats.IndexedVectorsCount
	result.SegmentsCount = stats.SegmentsCount
	return result, nil
}

func (service *Service) ListDatabaseRecords(ctx context.Context, request ListDatabaseRecordsRequest) (ListDatabaseRecordsResult, error) {
	if err := ctx.Err(); err != nil {
		return ListDatabaseRecordsResult{}, err
	}
	if service.vectorStore == nil {
		return ListDatabaseRecordsResult{}, fmt.Errorf("%w: vector database records", domain.ErrUnavailable)
	}
	collection, err := service.databaseCollection(request.Collection)
	if err != nil {
		return ListDatabaseRecordsResult{}, err
	}
	limit := request.Limit
	if limit == 0 {
		limit = defaultDatabaseRecordLimit
	}
	if limit < 1 || limit > maxDatabaseRecordLimit {
		return ListDatabaseRecordsResult{}, fmt.Errorf("%w: record limit must be between 1 and %d", domain.ErrInvalidArgument, maxDatabaseRecordLimit)
	}
	cursor := strings.TrimSpace(request.Cursor)
	if len(cursor) > maxDatabaseCursorLength {
		return ListDatabaseRecordsResult{}, fmt.Errorf("%w: record cursor is too long", domain.ErrInvalidArgument)
	}
	recordKind := ports.VectorRecordKind(strings.TrimSpace(request.RecordKind))
	if !validDatabaseRecordKind(recordKind) {
		return ListDatabaseRecordsResult{}, fmt.Errorf("%w: unsupported record kind %q", domain.ErrInvalidArgument, request.RecordKind)
	}
	documentID := strings.TrimSpace(request.DocumentID)
	page, err := service.vectorStore.List(ctx, ports.VectorListQuery{
		Collection: collection,
		Limit:      limit,
		Cursor:     cursor,
		RecordKind: recordKind,
		DocumentID: documentID,
	})
	if err != nil {
		return ListDatabaseRecordsResult{}, fmt.Errorf("list vector database records: %w", err)
	}
	records := make([]DatabaseRecord, 0, len(page.Records))
	for _, record := range page.Records {
		kind := record.Kind
		if kind == "" {
			kind = ports.VectorRecordChild
		}
		records = append(records, DatabaseRecord{
			ID:         record.ID,
			DocumentID: record.DocumentID,
			ChunkID:    record.ChunkID,
			ParentID:   record.ParentID,
			RecordKind: string(kind),
			Content:    record.Content,
			Metadata:   maps.Clone(record.Metadata),
		})
	}
	return ListDatabaseRecordsResult{
		Collection: collection,
		Records:    records,
		NextCursor: page.NextCursor,
	}, nil
}

func (service *Service) DeleteDatabaseRecord(ctx context.Context, request DeleteDatabaseRecordRequest) error {
	collection, err := service.databaseCollection(request.Collection)
	if err != nil {
		return err
	}
	recordID := strings.TrimSpace(request.ID)
	if recordID == "" {
		return fmt.Errorf("%w: record id is required", domain.ErrInvalidArgument)
	}
	return service.deleteDatabaseRecords(ctx, ports.DeleteSelector{Collection: collection, IDs: []string{recordID}})
}

func (service *Service) DeleteDatabaseDocument(ctx context.Context, request DeleteDatabaseDocumentRequest) error {
	collection, err := service.databaseCollection(request.Collection)
	if err != nil {
		return err
	}
	documentID := strings.TrimSpace(request.DocumentID)
	if documentID == "" {
		return fmt.Errorf("%w: document_id is required", domain.ErrInvalidArgument)
	}
	return service.deleteDatabaseRecords(ctx, ports.DeleteSelector{Collection: collection, DocumentIDs: []string{documentID}})
}

func (service *Service) deleteDatabaseRecords(ctx context.Context, selector ports.DeleteSelector) error {
	if service.vectorStore == nil {
		return fmt.Errorf("%w: vector database records", domain.ErrUnavailable)
	}
	vectorErr := service.vectorStore.Delete(ctx, selector)
	var lexicalErr error
	if service.lexicalIndex != nil {
		lexicalErr = service.lexicalIndex.Delete(ctx, selector)
	}
	if err := errors.Join(vectorErr, lexicalErr); err != nil {
		return fmt.Errorf("delete database records: %w", err)
	}
	return nil
}

func (service *Service) databaseCollection(value string) (string, error) {
	collection := strings.TrimSpace(value)
	if collection == "" {
		collection = strings.TrimSpace(service.options.DefaultCollection)
	}
	if collection == "" {
		return "", fmt.Errorf("%w: collection is required", domain.ErrInvalidArgument)
	}
	return collection, nil
}

func validDatabaseRecordKind(kind ports.VectorRecordKind) bool {
	switch kind {
	case "", ports.VectorRecordChild, ports.VectorRecordParent, ports.VectorRecordSummary:
		return true
	default:
		return false
	}
}
