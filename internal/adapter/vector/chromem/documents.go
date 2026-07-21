package chromem

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"

	chromemdb "github.com/philippgille/chromem-go"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	documentIDMetadataKey = "_system.document_id"
	chunkIDMetadataKey    = "_system.chunk_id"
	parentIDMetadataKey   = "_system.parent_id"
	recordKindMetadataKey = "_system.record_kind"
	metadataJSONKey       = "_system.metadata"
	parentContentKey      = "_system.parent_content"
	parentMetadataJSONKey = "_system.parent_metadata"
)

func (store *Store) Upsert(ctx context.Context, collection string, records []ports.VectorRecord) error {
	state, release, err := store.collection(collection)
	if err != nil {
		return err
	}
	defer release()
	if len(records) == 0 {
		return nil
	}

	documents := make([]chromemdb.Document, 0, len(records))
	for _, record := range records {
		if strings.TrimSpace(record.ID) == "" {
			return fmt.Errorf("chromem vector record ID is required")
		}
		if err := validateVector(record.Vector, state.definition.Dimensions); err != nil {
			return fmt.Errorf("chromem vector record %q: %w", record.ID, err)
		}
		metadata, err := encodeRecordMetadata(record)
		if err != nil {
			return fmt.Errorf("encode chromem vector record %q metadata: %w", record.ID, err)
		}
		documents = append(documents, chromemdb.Document{
			ID:        record.ID,
			Metadata:  metadata,
			Embedding: record.Vector,
			Content:   record.Content,
		})
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	for _, document := range documents {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := state.collection.AddDocument(ctx, document); err != nil {
			return fmt.Errorf("upsert chromem document %q: %w", document.ID, err)
		}
	}
	return nil
}

func (store *Store) Search(ctx context.Context, query ports.VectorQuery) ([]domain.SearchHit, error) {
	state, release, err := store.collection(query.Collection)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := validateVector(query.Vector, state.definition.Dimensions); err != nil {
		return nil, fmt.Errorf("chromem search vector: %w", err)
	}
	if query.TopK <= 0 {
		return nil, fmt.Errorf("chromem search top_k must be greater than zero")
	}
	if math.IsNaN(query.MinScore) || math.IsInf(query.MinScore, 0) {
		return nil, fmt.Errorf("chromem search min_score must be finite")
	}
	if err := validateMetadataFilter(query.Filter); err != nil {
		return nil, err
	}
	if err := validateRecordKind(query.RecordKind); err != nil {
		return nil, err
	}
	documentIDs, err := validatedDocumentIDs(query.DocumentIDs)
	if err != nil {
		return nil, err
	}

	state.mu.RLock()
	defer state.mu.RUnlock()
	count := state.collection.Count()
	if count == 0 {
		return []domain.SearchHit{}, nil
	}
	limit := query.TopK
	if len(query.Filter) > 0 || query.RecordKind != "" || len(documentIDs) > 0 {
		limit = count
	} else if limit > count {
		limit = count
	}
	results, err := state.collection.QueryEmbedding(ctx, query.Vector, limit, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("search chromem collection %q: %w", query.Collection, err)
	}

	hits := make([]domain.SearchHit, 0, min(query.TopK, len(results)))
	for _, result := range results {
		hit, err := chromemSearchHit(result)
		if err != nil {
			return nil, err
		}
		if len(query.Filter) > 0 && !metadataMatchesFilter(hit.Metadata, query.Filter) {
			continue
		}
		if query.RecordKind != "" && hit.RecordKind != string(query.RecordKind) {
			continue
		}
		if len(documentIDs) > 0 {
			if _, exists := documentIDs[hit.DocumentID]; !exists {
				continue
			}
		}
		if query.MinScore != 0 && hit.Score < query.MinScore {
			continue
		}
		hits = append(hits, hit)
		if len(hits) == query.TopK {
			break
		}
	}
	return hits, nil
}

func (store *Store) Get(ctx context.Context, collection string, ids []string) ([]domain.SearchHit, error) {
	state, release, err := store.collection(collection)
	if err != nil {
		return nil, err
	}
	defer release()
	if len(ids) == 0 {
		return []domain.SearchHit{}, nil
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	hits := make([]domain.SearchHit, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("chromem get IDs cannot be empty")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		document, err := state.collection.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("get chromem document %q: %w", id, err)
		}
		hit, err := chromemStoredHit(document.ID, document.Content, document.Metadata)
		if err != nil {
			return nil, fmt.Errorf("decode chromem document %q: %w", id, err)
		}
		hits = append(hits, hit)
	}
	return hits, nil
}

func (store *Store) List(ctx context.Context, query ports.VectorListQuery) (ports.VectorRecordPage, error) {
	state, release, err := store.collection(query.Collection)
	if err != nil {
		return ports.VectorRecordPage{}, err
	}
	defer release()
	if query.Limit <= 0 {
		return ports.VectorRecordPage{}, fmt.Errorf("chromem list limit must be greater than zero")
	}
	if err := validateRecordKind(query.RecordKind); err != nil {
		return ports.VectorRecordPage{}, err
	}
	documentID := strings.TrimSpace(query.DocumentID)

	state.mu.RLock()
	defer state.mu.RUnlock()
	count := state.collection.Count()
	if count == 0 {
		return ports.VectorRecordPage{Records: []ports.VectorRecord{}}, nil
	}
	results, err := state.collection.QueryEmbedding(ctx, probeVector(state.definition.Dimensions), count, nil, nil)
	if err != nil {
		return ports.VectorRecordPage{}, fmt.Errorf("list chromem collection %q: %w", query.Collection, err)
	}
	records := make([]ports.VectorRecord, 0, len(results))
	for _, result := range results {
		hit, err := chromemSearchHit(result)
		if err != nil {
			return ports.VectorRecordPage{}, err
		}
		kind := ports.VectorRecordKind(hit.RecordKind)
		if kind == "" {
			kind = ports.VectorRecordChild
		}
		if query.RecordKind != "" && kind != query.RecordKind {
			continue
		}
		if documentID != "" && hit.DocumentID != documentID {
			continue
		}
		records = append(records, ports.VectorRecord{
			ID:             hit.ID,
			DocumentID:     hit.DocumentID,
			ChunkID:        hit.ChunkID,
			ParentID:       hit.ParentID,
			Kind:           kind,
			Content:        hit.Content,
			Metadata:       hit.Metadata,
			ParentContent:  hit.ParentContent,
			ParentMetadata: hit.ParentMetadata,
		})
	}
	sort.Slice(records, func(left, right int) bool {
		return records[left].ID < records[right].ID
	})
	start := sort.Search(len(records), func(index int) bool {
		return records[index].ID > query.Cursor
	})
	end := min(start+query.Limit, len(records))
	page := ports.VectorRecordPage{Records: append([]ports.VectorRecord(nil), records[start:end]...)}
	if end < len(records) && end > start {
		page.NextCursor = records[end-1].ID
	}
	return page, nil
}

func (store *Store) Delete(ctx context.Context, selector ports.DeleteSelector) error {
	state, release, err := store.collection(selector.Collection)
	if err != nil {
		return err
	}
	defer release()
	modes := 0
	if len(selector.IDs) > 0 {
		modes++
	}
	if len(selector.DocumentIDs) > 0 {
		modes++
	}
	if len(selector.Filter) > 0 {
		modes++
	}
	if modes != 1 {
		return fmt.Errorf("chromem delete requires exactly one selector: ids, document_ids, or filter")
	}
	if err := validateMetadataFilter(selector.Filter); err != nil {
		return err
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	switch {
	case len(selector.IDs) > 0:
		for _, id := range selector.IDs {
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("chromem delete IDs cannot be empty")
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := state.collection.Delete(ctx, nil, nil, selector.IDs...); err != nil {
			return fmt.Errorf("delete chromem documents by ID: %w", err)
		}
	case len(selector.DocumentIDs) > 0:
		for _, documentID := range selector.DocumentIDs {
			if strings.TrimSpace(documentID) == "" {
				return fmt.Errorf("chromem document IDs cannot be empty")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := state.collection.Delete(ctx, map[string]string{documentIDMetadataKey: documentID}, nil); err != nil {
				return fmt.Errorf("delete chromem documents for document %q: %w", documentID, err)
			}
		}
	default:
		ids, err := matchingDocumentIDs(ctx, state, selector.Filter)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := state.collection.Delete(ctx, nil, nil, ids...); err != nil {
			return fmt.Errorf("delete chromem documents by metadata: %w", err)
		}
	}
	return nil
}

func matchingDocumentIDs(ctx context.Context, state *collectionState, filter domain.Filter) ([]string, error) {
	count := state.collection.Count()
	if count == 0 {
		return nil, nil
	}
	results, err := state.collection.QueryEmbedding(ctx, probeVector(state.definition.Dimensions), count, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("scan chromem collection for deletion: %w", err)
	}
	ids := make([]string, 0)
	for _, result := range results {
		metadata, err := decodeUserMetadata(result.Metadata)
		if err != nil {
			return nil, fmt.Errorf("decode chromem document %q metadata: %w", result.ID, err)
		}
		if metadataMatchesFilter(metadata, filter) {
			ids = append(ids, result.ID)
		}
	}
	return ids, nil
}

func encodeRecordMetadata(record ports.VectorRecord) (map[string]string, error) {
	kind := record.Kind
	if kind == "" {
		kind = ports.VectorRecordChild
	}
	if err := validateRecordKind(kind); err != nil {
		return nil, err
	}
	metadata := map[string]string{
		documentIDMetadataKey: record.DocumentID,
		chunkIDMetadataKey:    record.ChunkID,
		parentIDMetadataKey:   record.ParentID,
		recordKindMetadataKey: string(kind),
	}
	if record.ParentContent != "" {
		metadata[parentContentKey] = record.ParentContent
	}
	if record.Metadata != nil {
		encoded, err := json.Marshal(record.Metadata)
		if err != nil {
			return nil, err
		}
		metadata[metadataJSONKey] = string(encoded)
	}
	if record.ParentMetadata != nil {
		encoded, err := json.Marshal(record.ParentMetadata)
		if err != nil {
			return nil, err
		}
		metadata[parentMetadataJSONKey] = string(encoded)
	}
	return metadata, nil
}

func chromemSearchHit(result chromemdb.Result) (domain.SearchHit, error) {
	hit, err := chromemStoredHit(result.ID, result.Content, result.Metadata)
	if err != nil {
		return domain.SearchHit{}, fmt.Errorf("decode chromem document %q metadata: %w", result.ID, err)
	}
	hit.Score = float64(result.Similarity)
	return hit, nil
}

func chromemStoredHit(id, content string, internalMetadata map[string]string) (domain.SearchHit, error) {
	metadata, err := decodeUserMetadata(internalMetadata)
	if err != nil {
		return domain.SearchHit{}, err
	}
	parentMetadata, err := decodeJSONMetadata(internalMetadata, parentMetadataJSONKey)
	if err != nil {
		return domain.SearchHit{}, err
	}
	hit := domain.SearchHit{
		ID:             id,
		DocumentID:     internalMetadata[documentIDMetadataKey],
		ChunkID:        internalMetadata[chunkIDMetadataKey],
		ParentID:       internalMetadata[parentIDMetadataKey],
		Content:        content,
		Metadata:       metadata,
		RecordKind:     internalMetadata[recordKindMetadataKey],
		ParentContent:  internalMetadata[parentContentKey],
		ParentMetadata: parentMetadata,
	}
	if metadata != nil {
		hit.URI, _ = metadata["uri"].(string)
	}
	return hit, nil
}

func validateRecordKind(kind ports.VectorRecordKind) error {
	switch kind {
	case "", ports.VectorRecordChild, ports.VectorRecordParent, ports.VectorRecordSummary:
		return nil
	default:
		return fmt.Errorf("unsupported vector record kind %q", kind)
	}
}

func validatedDocumentIDs(values []string) (map[string]struct{}, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, fmt.Errorf("chromem search document IDs cannot be empty")
		}
		result[value] = struct{}{}
	}
	return result, nil
}

func decodeUserMetadata(metadata map[string]string) (map[string]any, error) {
	return decodeJSONMetadata(metadata, metadataJSONKey)
}

func decodeJSONMetadata(metadata map[string]string, key string) (map[string]any, error) {
	encoded, exists := metadata[key]
	if !exists {
		return nil, nil
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(encoded), &result); err != nil {
		return nil, err
	}
	return result, nil
}

func validateVector(vector []float32, dimensions int) error {
	if len(vector) == 0 {
		return fmt.Errorf("vector is required")
	}
	if len(vector) != dimensions {
		return fmt.Errorf("vector has dimension %d, expected %d", len(vector), dimensions)
	}
	var magnitudeSquared float64
	for _, component := range vector {
		value := float64(component)
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("vector values must be finite")
		}
		magnitudeSquared += value * value
	}
	if magnitudeSquared == 0 {
		return fmt.Errorf("vector must not be zero")
	}
	return nil
}

func validateMetadataFilter(filter domain.Filter) error {
	for key, value := range filter {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("chromem filter keys cannot be empty")
		}
		if nested, ok := filterMap(value); ok {
			if err := validateMetadataFilter(domain.Filter(nested)); err != nil {
				return err
			}
			continue
		}
		if value == nil {
			continue
		}
		if values, ok := filterSlice(value); ok {
			if len(values) == 0 {
				return fmt.Errorf("chromem filter %q cannot use an empty list", key)
			}
			for _, item := range values {
				if err := validateFilterScalar(item); err != nil {
					return fmt.Errorf("chromem filter %q contains an unsupported list value", key)
				}
			}
			continue
		}
		if err := validateFilterScalar(value); err != nil {
			return fmt.Errorf("chromem filter %q has unsupported value type %T", key, value)
		}
	}
	return nil
}

func validateFilterScalar(value any) error {
	if value == nil {
		return fmt.Errorf("nil is not a scalar")
	}
	if number, ok := numericString(value); ok {
		if _, valid := new(big.Rat).SetString(number); !valid {
			return fmt.Errorf("invalid number")
		}
		return nil
	}
	kind := reflect.TypeOf(value).Kind()
	if kind == reflect.String || kind == reflect.Bool {
		return nil
	}
	return fmt.Errorf("unsupported scalar")
}

func metadataMatchesFilter(metadata map[string]any, filter domain.Filter) bool {
	for key, expected := range filter {
		actual, exists := metadata[key]
		if nested, ok := filterMap(expected); ok {
			if len(nested) == 0 {
				continue
			}
			actualMap, valid := filterMap(actual)
			if !exists || !valid || !metadataMatchesFilter(actualMap, domain.Filter(nested)) {
				return false
			}
			continue
		}
		if expected == nil {
			if exists && actual != nil {
				return false
			}
			continue
		}
		if expectedValues, ok := filterSlice(expected); ok {
			if !anyScalarMatches(actual, expectedValues) {
				return false
			}
			continue
		}
		if !anyScalarMatches(actual, []any{expected}) {
			return false
		}
	}
	return true
}

func anyScalarMatches(actual any, expected []any) bool {
	actualValues, isSlice := filterSlice(actual)
	if !isSlice {
		actualValues = []any{actual}
	}
	for _, actualValue := range actualValues {
		for _, expectedValue := range expected {
			if scalarEqual(actualValue, expectedValue) {
				return true
			}
		}
	}
	return false
}

func scalarEqual(left, right any) bool {
	leftNumber, leftIsNumber := numericString(left)
	rightNumber, rightIsNumber := numericString(right)
	if leftIsNumber || rightIsNumber {
		if !leftIsNumber || !rightIsNumber {
			return false
		}
		leftValue, leftValid := new(big.Rat).SetString(leftNumber)
		rightValue, rightValid := new(big.Rat).SetString(rightNumber)
		return leftValid && rightValid && leftValue.Cmp(rightValue) == 0
	}
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftValue := reflect.ValueOf(left)
	rightValue := reflect.ValueOf(right)
	if leftValue.Kind() != rightValue.Kind() {
		return false
	}
	switch leftValue.Kind() {
	case reflect.String:
		return leftValue.String() == rightValue.String()
	case reflect.Bool:
		return leftValue.Bool() == rightValue.Bool()
	default:
		return false
	}
}

func numericString(value any) (string, bool) {
	if number, ok := value.(json.Number); ok {
		return number.String(), true
	}
	if value == nil {
		return "", false
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(reflected.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(reflected.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		value := reflected.Float()
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return "", false
		}
		return strconv.FormatFloat(value, 'g', -1, reflected.Type().Bits()), true
	default:
		return "", false
	}
}

func filterMap(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case domain.Filter:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

func filterSlice(value any) ([]any, bool) {
	if value == nil {
		return nil, false
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, false
	}
	values := make([]any, reflected.Len())
	for index := 0; index < reflected.Len(); index++ {
		values[index] = reflected.Index(index).Interface()
	}
	return values, true
}
