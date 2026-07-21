package qdrant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const internalPayloadKey = "_system"

var _ ports.VectorStore = (*Store)(nil)
var _ ports.VectorCollectionLister = (*Store)(nil)

type qdrantPoint struct {
	ID      string         `json:"id"`
	Vector  []float32      `json:"vector"`
	Payload map[string]any `json:"payload"`
}

type upsertPointsRequest struct {
	Points []qdrantPoint `json:"points"`
}

type scoredPoint struct {
	ID      json.RawMessage `json:"id"`
	Score   float64         `json:"score"`
	Payload map[string]any  `json:"payload"`
}

func (store *Store) Upsert(ctx context.Context, collection string, records []ports.VectorRecord) error {
	if strings.TrimSpace(collection) == "" {
		return fmt.Errorf("qdrant collection name is required")
	}
	if len(records) == 0 {
		return nil
	}
	points := make([]qdrantPoint, 0, len(records))
	for _, record := range records {
		if strings.TrimSpace(record.ID) == "" {
			return fmt.Errorf("qdrant vector record ID is required")
		}
		if len(record.Vector) == 0 {
			return fmt.Errorf("qdrant vector record %q has an empty vector", record.ID)
		}
		kind := record.Kind
		if kind == "" {
			kind = ports.VectorRecordChild
		}
		if err := validateRecordKind(kind); err != nil {
			return err
		}
		internalPayload := map[string]any{
			"id":          record.ID,
			"document_id": record.DocumentID,
			"chunk_id":    record.ChunkID,
			"parent_id":   record.ParentID,
			"record_kind": string(kind),
			"content":     record.Content,
		}
		if record.ParentContent != "" {
			internalPayload["parent_content"] = record.ParentContent
		}
		if record.ParentMetadata != nil {
			internalPayload["parent_metadata"] = record.ParentMetadata
		}
		payload := map[string]any{internalPayloadKey: internalPayload}
		if record.Metadata != nil {
			payload["metadata"] = record.Metadata
		}
		points = append(points, qdrantPoint{
			ID:      deterministicPointID(record.ID),
			Vector:  record.Vector,
			Payload: payload,
		})
	}
	batches, err := splitQdrantPointBatches(points, store.maxUpsertBytes)
	if err != nil {
		return err
	}
	query := url.Values{"wait": []string{"true"}}
	path := "/collections/" + url.PathEscape(collection) + "/points"
	for index, batch := range batches {
		body := upsertPointsRequest{Points: batch}
		if err := store.do(ctx, http.MethodPut, path, query, body, nil); err != nil {
			return fmt.Errorf("upsert qdrant points batch %d/%d: %w", index+1, len(batches), err)
		}
	}
	return nil
}

func splitQdrantPointBatches(points []qdrantPoint, maxBytes int) ([][]qdrantPoint, error) {
	const envelopeBytes = len(`{"points":[]}`)
	if maxBytes <= envelopeBytes {
		return nil, fmt.Errorf("qdrant upsert request limit must exceed %d bytes", envelopeBytes)
	}

	batches := make([][]qdrantPoint, 0, 1)
	batchStart := 0
	batchBytes := envelopeBytes
	for index, point := range points {
		encoded, err := json.Marshal(point)
		if err != nil {
			return nil, fmt.Errorf("encode qdrant point %q: %w", point.ID, err)
		}
		pointBytes := len(encoded)
		if pointBytes+envelopeBytes > maxBytes {
			return nil, fmt.Errorf("qdrant point %q requires %d bytes, exceeding the %d-byte upsert limit", point.ID, pointBytes+envelopeBytes, maxBytes)
		}
		separatorBytes := 0
		if index > batchStart {
			separatorBytes = 1
		}
		if batchBytes+separatorBytes+pointBytes > maxBytes {
			batches = append(batches, points[batchStart:index])
			batchStart = index
			batchBytes = envelopeBytes
			separatorBytes = 0
		}
		batchBytes += separatorBytes + pointBytes
	}
	if batchStart < len(points) {
		batches = append(batches, points[batchStart:])
	}
	return batches, nil
}

func (store *Store) Search(ctx context.Context, queryValue ports.VectorQuery) ([]domain.SearchHit, error) {
	if strings.TrimSpace(queryValue.Collection) == "" {
		return nil, fmt.Errorf("qdrant collection name is required")
	}
	if len(queryValue.Vector) == 0 {
		return nil, fmt.Errorf("qdrant search vector is required")
	}
	if queryValue.TopK <= 0 {
		return nil, fmt.Errorf("qdrant search top_k must be greater than zero")
	}
	if queryValue.HNSWEf != nil && *queryValue.HNSWEf <= 0 {
		return nil, fmt.Errorf("qdrant search hnsw_ef must be greater than zero")
	}
	withPayload, err := vectorPayloadSelector(queryValue.PayloadMode)
	if err != nil {
		return nil, err
	}
	filter, err := buildMetadataFilter(queryValue.Filter)
	if err != nil {
		return nil, err
	}
	if err := validateRecordKind(queryValue.RecordKind); err != nil {
		return nil, err
	}
	documentIDs, err := normalizeQueryDocumentIDs(queryValue.DocumentIDs)
	if err != nil {
		return nil, err
	}
	if queryValue.RecordKind != "" {
		condition := map[string]any{
			"key":   internalPayloadKey + ".record_kind",
			"match": map[string]any{"value": queryValue.RecordKind},
		}
		if filter == nil {
			filter = map[string]any{"must": []map[string]any{condition}}
		} else {
			filter["must"] = append(filter["must"].([]map[string]any), condition)
		}
	}
	if len(documentIDs) > 0 {
		condition := map[string]any{
			"key":   internalPayloadKey + ".document_id",
			"match": map[string]any{"any": documentIDs},
		}
		if filter == nil {
			filter = map[string]any{"must": []map[string]any{condition}}
		} else {
			filter["must"] = append(filter["must"].([]map[string]any), condition)
		}
	}
	body := struct {
		Vector         []float32      `json:"vector"`
		Filter         map[string]any `json:"filter,omitempty"`
		Limit          int            `json:"limit"`
		Params         *searchParams  `json:"params,omitempty"`
		ScoreThreshold *float64       `json:"score_threshold,omitempty"`
		WithPayload    any            `json:"with_payload"`
		WithVector     bool           `json:"with_vector"`
	}{
		Vector:      queryValue.Vector,
		Filter:      filter,
		Limit:       queryValue.TopK,
		WithPayload: withPayload,
		WithVector:  false,
	}
	hnswEf := store.hnswEf
	if queryValue.HNSWEf != nil {
		hnswEf = *queryValue.HNSWEf
	}
	if hnswEf > 0 || store.scalarQuantization.Enabled {
		body.Params = &searchParams{HNSWEf: hnswEf}
		if store.scalarQuantization.Enabled {
			body.Params.Quantization = &quantizationSearchParams{
				Ignore:  false,
				Rescore: store.scalarQuantization.Rescore,
			}
		}
	}
	if queryValue.MinScore != 0 {
		body.ScoreThreshold = &queryValue.MinScore
	}
	var response struct {
		Result []scoredPoint `json:"result"`
	}
	path := "/collections/" + url.PathEscape(queryValue.Collection) + "/points/search"
	if err := store.do(ctx, http.MethodPost, path, nil, body, &response); err != nil {
		return nil, fmt.Errorf("search qdrant points: %w", err)
	}
	hits := make([]domain.SearchHit, 0, len(response.Result))
	for _, point := range response.Result {
		hits = append(hits, searchHit(point))
	}
	return hits, nil
}

type payloadSelector struct {
	Include []string `json:"include"`
}

func vectorPayloadSelector(mode ports.VectorPayloadMode) (any, error) {
	switch mode {
	case "", ports.VectorPayloadFull:
		return true, nil
	case ports.VectorPayloadIdentity:
		return payloadSelector{Include: []string{
			internalPayloadKey + ".id",
			internalPayloadKey + ".document_id",
		}}, nil
	case ports.VectorPayloadCandidate:
		return payloadSelector{Include: []string{
			internalPayloadKey + ".id",
			internalPayloadKey + ".document_id",
			internalPayloadKey + ".chunk_id",
			internalPayloadKey + ".parent_id",
			internalPayloadKey + ".record_kind",
			"metadata.quality_score",
			"metadata.authority",
			"metadata.updated_at",
		}}, nil
	default:
		return nil, fmt.Errorf("unsupported qdrant payload mode %q", mode)
	}
}

type searchParams struct {
	HNSWEf       int                       `json:"hnsw_ef,omitempty"`
	Quantization *quantizationSearchParams `json:"quantization,omitempty"`
}

type quantizationSearchParams struct {
	Ignore  bool `json:"ignore"`
	Rescore bool `json:"rescore"`
}

func (store *Store) Get(ctx context.Context, collection string, ids []string) ([]domain.SearchHit, error) {
	if strings.TrimSpace(collection) == "" {
		return nil, fmt.Errorf("qdrant collection name is required")
	}
	if len(ids) == 0 {
		return []domain.SearchHit{}, nil
	}
	pointIDs := make([]string, len(ids))
	for index, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("qdrant get IDs cannot be empty")
		}
		pointIDs[index] = deterministicPointID(id)
	}
	points, err := store.retrievePoints(ctx, collection, pointIDs)
	if err != nil {
		return nil, fmt.Errorf("get qdrant points: %w", err)
	}
	hits := make([]domain.SearchHit, 0, len(points))
	for _, point := range points {
		hits = append(hits, searchHit(point))
	}
	return hits, nil
}

func (store *Store) retrievePoints(ctx context.Context, collection string, pointIDs []string) ([]scoredPoint, error) {
	if len(pointIDs) == 0 {
		return []scoredPoint{}, nil
	}
	body := struct {
		IDs         []string `json:"ids"`
		WithPayload bool     `json:"with_payload"`
		WithVector  bool     `json:"with_vector"`
	}{IDs: pointIDs, WithPayload: true, WithVector: false}
	var response struct {
		Result []scoredPoint `json:"result"`
	}
	path := "/collections/" + url.PathEscape(collection) + "/points"
	if err := store.do(ctx, http.MethodPost, path, nil, body, &response); err != nil {
		return nil, err
	}
	return response.Result, nil
}

func (store *Store) List(ctx context.Context, queryValue ports.VectorListQuery) (ports.VectorRecordPage, error) {
	if strings.TrimSpace(queryValue.Collection) == "" {
		return ports.VectorRecordPage{}, fmt.Errorf("qdrant collection name is required")
	}
	if queryValue.Limit <= 0 {
		return ports.VectorRecordPage{}, fmt.Errorf("qdrant list limit must be greater than zero")
	}
	if err := validateRecordKind(queryValue.RecordKind); err != nil {
		return ports.VectorRecordPage{}, err
	}
	must := make([]map[string]any, 0, 2)
	if queryValue.RecordKind != "" {
		must = append(must, map[string]any{
			"key":   internalPayloadKey + ".record_kind",
			"match": map[string]any{"value": queryValue.RecordKind},
		})
	}
	if documentID := strings.TrimSpace(queryValue.DocumentID); documentID != "" {
		must = append(must, map[string]any{
			"key":   internalPayloadKey + ".document_id",
			"match": map[string]any{"value": documentID},
		})
	}
	body := struct {
		Limit       int            `json:"limit"`
		Offset      string         `json:"offset,omitempty"`
		Filter      map[string]any `json:"filter,omitempty"`
		WithPayload bool           `json:"with_payload"`
		WithVector  bool           `json:"with_vector"`
	}{
		Limit:       queryValue.Limit,
		Offset:      strings.TrimSpace(queryValue.Cursor),
		WithPayload: true,
		WithVector:  false,
	}
	if len(must) > 0 {
		body.Filter = map[string]any{"must": must}
	}
	var response struct {
		Result struct {
			Points         []scoredPoint   `json:"points"`
			NextPageOffset json.RawMessage `json:"next_page_offset"`
		} `json:"result"`
	}
	path := "/collections/" + url.PathEscape(queryValue.Collection) + "/points/scroll"
	if err := store.do(ctx, http.MethodPost, path, nil, body, &response); err != nil {
		return ports.VectorRecordPage{}, fmt.Errorf("list qdrant points: %w", err)
	}
	page := ports.VectorRecordPage{Records: make([]ports.VectorRecord, 0, len(response.Result.Points))}
	for _, point := range response.Result.Points {
		hit := searchHit(point)
		page.Records = append(page.Records, ports.VectorRecord{
			ID:             hit.ID,
			DocumentID:     hit.DocumentID,
			ChunkID:        hit.ChunkID,
			ParentID:       hit.ParentID,
			Kind:           ports.VectorRecordKind(hit.RecordKind),
			Content:        hit.Content,
			Metadata:       hit.Metadata,
			ParentContent:  hit.ParentContent,
			ParentMetadata: hit.ParentMetadata,
		})
	}
	rawCursor := strings.TrimSpace(string(response.Result.NextPageOffset))
	if rawCursor != "" && rawCursor != "null" {
		page.NextCursor = rawPointID(response.Result.NextPageOffset)
	}
	return page, nil
}

func (store *Store) Delete(ctx context.Context, selector ports.DeleteSelector) error {
	if strings.TrimSpace(selector.Collection) == "" {
		return fmt.Errorf("qdrant collection name is required")
	}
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
		return fmt.Errorf("qdrant delete requires exactly one selector: ids, document_ids, or filter")
	}

	var body map[string]any
	switch {
	case len(selector.IDs) > 0:
		pointIDs := make([]string, 0, len(selector.IDs))
		for _, id := range selector.IDs {
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("qdrant delete IDs cannot be empty")
			}
			pointIDs = append(pointIDs, deterministicPointID(id))
		}
		body = map[string]any{"points": pointIDs}
	case len(selector.DocumentIDs) > 0:
		body = map[string]any{"filter": map[string]any{
			"must": []map[string]any{{
				"key":   internalPayloadKey + ".document_id",
				"match": map[string]any{"any": selector.DocumentIDs},
			}},
		}}
	default:
		filter, err := buildMetadataFilter(selector.Filter)
		if err != nil {
			return err
		}
		body = map[string]any{"filter": filter}
	}

	query := url.Values{"wait": []string{"true"}}
	path := "/collections/" + url.PathEscape(selector.Collection) + "/points/delete"
	if err := store.do(ctx, http.MethodPost, path, query, body, nil); err != nil {
		return fmt.Errorf("delete qdrant points: %w", err)
	}
	return nil
}

func searchHit(point scoredPoint) domain.SearchHit {
	hit := domain.SearchHit{ID: rawPointID(point.ID), Score: point.Score}
	internalPayload, _ := point.Payload[internalPayloadKey].(map[string]any)
	if value, ok := internalPayload["id"].(string); ok && value != "" {
		hit.ID = value
	}
	hit.DocumentID, _ = internalPayload["document_id"].(string)
	hit.ChunkID, _ = internalPayload["chunk_id"].(string)
	hit.ParentID, _ = internalPayload["parent_id"].(string)
	hit.RecordKind, _ = internalPayload["record_kind"].(string)
	hit.Content, _ = internalPayload["content"].(string)
	hit.ParentContent, _ = internalPayload["parent_content"].(string)
	hit.ParentMetadata, _ = internalPayload["parent_metadata"].(map[string]any)
	hit.Metadata, _ = point.Payload["metadata"].(map[string]any)
	if hit.Metadata != nil {
		hit.URI, _ = hit.Metadata["uri"].(string)
	}
	return hit
}

func validateRecordKind(kind ports.VectorRecordKind) error {
	switch kind {
	case "", ports.VectorRecordChild, ports.VectorRecordParent, ports.VectorRecordSummary:
		return nil
	default:
		return fmt.Errorf("unsupported vector record kind %q", kind)
	}
}

func normalizeQueryDocumentIDs(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, fmt.Errorf("qdrant search document IDs cannot be empty")
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result, nil
}

func rawPointID(value json.RawMessage) string {
	var stringValue string
	if err := json.Unmarshal(value, &stringValue); err == nil {
		return stringValue
	}
	return strings.TrimSpace(string(value))
}

func deterministicPointID(id string) string {
	hash := sha256.Sum256([]byte("vector-point:" + id))
	value := hash[:16]
	value[6] = (value[6] & 0x0f) | 0x50
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}
