package qdrant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/dengzii/hound/internal/ports"
)

type vectorParams struct {
	Size     int    `json:"size"`
	Distance string `json:"distance"`
	OnDisk   bool   `json:"on_disk,omitempty"`
}

type hnswParams struct {
	OnDisk bool `json:"on_disk"`
}

type scalarQuantizationParams struct {
	Type      string  `json:"type"`
	Quantile  float64 `json:"quantile"`
	AlwaysRAM bool    `json:"always_ram"`
}

type quantizationConfig struct {
	Scalar *scalarQuantizationParams `json:"scalar,omitempty"`
}

type createCollectionRequest struct {
	Vectors            vectorParams        `json:"vectors"`
	HNSWConfig         *hnswParams         `json:"hnsw_config,omitempty"`
	OnDiskPayload      *bool               `json:"on_disk_payload,omitempty"`
	QuantizationConfig *quantizationConfig `json:"quantization_config,omitempty"`
}

type updateCollectionRequest struct {
	QuantizationConfig *quantizationConfig `json:"quantization_config"`
}

type createPayloadIndexRequest struct {
	FieldName   string `json:"field_name"`
	FieldSchema string `json:"field_schema"`
}

type collectionInfo struct {
	Status              string                     `json:"status"`
	IndexedVectorsCount uint64                     `json:"indexed_vectors_count"`
	PointsCount         uint64                     `json:"points_count"`
	SegmentsCount       uint64                     `json:"segments_count"`
	PayloadSchema       map[string]json.RawMessage `json:"payload_schema"`
	Config              struct {
		Params struct {
			Vectors json.RawMessage `json:"vectors"`
		} `json:"params"`
		QuantizationConfig json.RawMessage `json:"quantization_config"`
	} `json:"config"`
}

func (store *Store) Collections(ctx context.Context) ([]string, error) {
	var response struct {
		Result struct {
			Collections []struct {
				Name string `json:"name"`
			} `json:"collections"`
		} `json:"result"`
	}
	if err := store.do(ctx, http.MethodGet, "/collections", nil, nil, &response); err != nil {
		return nil, fmt.Errorf("list qdrant collections: %w", err)
	}
	collections := make([]string, 0, len(response.Result.Collections))
	for _, collection := range response.Result.Collections {
		if name := strings.TrimSpace(collection.Name); name != "" {
			collections = append(collections, name)
		}
	}
	sort.Strings(collections)
	return collections, nil
}

func (store *Store) Stats(ctx context.Context, collection string) (ports.VectorStoreStats, error) {
	if strings.TrimSpace(collection) == "" {
		return ports.VectorStoreStats{}, fmt.Errorf("qdrant collection name is required")
	}
	info, exists, err := store.getCollectionInfo(ctx, collection)
	if err != nil {
		return ports.VectorStoreStats{}, err
	}
	if !exists {
		return ports.VectorStoreStats{}, fmt.Errorf("qdrant collection %q does not exist", collection)
	}
	return ports.VectorStoreStats{
		Status:              info.Status,
		PointsCount:         info.PointsCount,
		IndexedVectorsCount: info.IndexedVectorsCount,
		SegmentsCount:       info.SegmentsCount,
	}, nil
}

func (store *Store) EnsureCollection(ctx context.Context, specification ports.CollectionSpec) error {
	if strings.TrimSpace(specification.Name) == "" {
		return fmt.Errorf("qdrant collection name is required")
	}
	if specification.Dimensions <= 0 {
		return fmt.Errorf("qdrant collection dimensions must be greater than zero")
	}
	distance, err := qdrantDistance(specification.Metric)
	if err != nil {
		return err
	}

	info, exists, err := store.getCollectionInfo(ctx, specification.Name)
	if err != nil {
		return err
	}
	if exists {
		var params vectorParams
		if err := json.Unmarshal(info.Config.Params.Vectors, &params); err != nil || params.Size == 0 {
			return fmt.Errorf("qdrant collection %q uses unsupported named vectors", specification.Name)
		}
		if err := validateCollection(specification, distance, params); err != nil {
			return err
		}
		if err := store.ensureScalarQuantization(ctx, specification.Name, info.Config.QuantizationConfig); err != nil {
			return err
		}
		return store.ensureDocumentIDPayloadIndex(ctx, specification.Name, info.PayloadSchema)
	}

	body := createCollectionRequest{
		Vectors: vectorParams{
			Size:     specification.Dimensions,
			Distance: distance,
			OnDisk:   store.onDisk,
		},
	}
	if store.hnswOnDisk {
		body.HNSWConfig = &hnswParams{OnDisk: true}
	}
	if store.onDiskPayload {
		body.OnDiskPayload = &store.onDiskPayload
	}
	body.QuantizationConfig = store.desiredQuantizationConfig()
	path := "/collections/" + url.PathEscape(specification.Name)
	if err := store.do(ctx, http.MethodPut, path, nil, body, nil); err != nil {
		info, exists, lookupErr := store.getCollectionInfo(ctx, specification.Name)
		if lookupErr == nil && exists {
			var existing vectorParams
			if decodeErr := json.Unmarshal(info.Config.Params.Vectors, &existing); decodeErr != nil || existing.Size == 0 {
				return fmt.Errorf("qdrant collection %q uses unsupported named vectors", specification.Name)
			}
			if validationErr := validateCollection(specification, distance, existing); validationErr != nil {
				return validationErr
			}
			if quantizationErr := store.ensureScalarQuantization(ctx, specification.Name, info.Config.QuantizationConfig); quantizationErr != nil {
				return quantizationErr
			}
			return store.ensureDocumentIDPayloadIndex(ctx, specification.Name, info.PayloadSchema)
		}
		return fmt.Errorf("create qdrant collection %q: %w", specification.Name, err)
	}
	return store.ensureDocumentIDPayloadIndex(ctx, specification.Name, nil)
}

func (store *Store) desiredQuantizationConfig() *quantizationConfig {
	if !store.scalarQuantization.Enabled {
		return nil
	}
	return &quantizationConfig{Scalar: &scalarQuantizationParams{
		Type:      "int8",
		Quantile:  store.scalarQuantization.Quantile,
		AlwaysRAM: store.scalarQuantization.AlwaysRAM,
	}}
}

func (store *Store) ensureScalarQuantization(ctx context.Context, collection string, raw json.RawMessage) error {
	desired := store.desiredQuantizationConfig()
	if desired == nil {
		return nil
	}
	encoded := strings.TrimSpace(string(raw))
	if encoded != "" && encoded != "null" && !strings.EqualFold(strings.Trim(encoded, `"`), "disabled") {
		var current quantizationConfig
		if err := json.Unmarshal(raw, &current); err != nil {
			return fmt.Errorf("decode qdrant collection %q quantization config: %w", collection, err)
		}
		if current.Scalar == nil {
			return fmt.Errorf("qdrant collection %q uses a non-scalar quantization configuration", collection)
		}
		if strings.EqualFold(current.Scalar.Type, desired.Scalar.Type) &&
			current.Scalar.Quantile == desired.Scalar.Quantile &&
			current.Scalar.AlwaysRAM == desired.Scalar.AlwaysRAM {
			return nil
		}
	}
	body := updateCollectionRequest{QuantizationConfig: desired}
	path := "/collections/" + url.PathEscape(collection)
	if err := store.do(ctx, http.MethodPatch, path, nil, body, nil); err != nil {
		return fmt.Errorf("configure scalar quantization for qdrant collection %q: %w", collection, err)
	}
	return nil
}

func (store *Store) EnsureScalarQuantization(ctx context.Context, collection string) error {
	collection = strings.TrimSpace(collection)
	if collection == "" {
		return fmt.Errorf("qdrant collection name is required")
	}
	info, exists, err := store.getCollectionInfo(ctx, collection)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("qdrant collection %q does not exist", collection)
	}
	return store.ensureScalarQuantization(ctx, collection, info.Config.QuantizationConfig)
}

func (store *Store) ensureDocumentIDPayloadIndex(ctx context.Context, collection string, schema map[string]json.RawMessage) error {
	fieldName := internalPayloadKey + ".document_id"
	if _, exists := schema[fieldName]; exists {
		return nil
	}
	body := createPayloadIndexRequest{FieldName: fieldName, FieldSchema: "keyword"}
	query := url.Values{"wait": []string{"true"}}
	path := "/collections/" + url.PathEscape(collection) + "/index"
	if err := store.do(ctx, http.MethodPut, path, query, body, nil); err != nil {
		return fmt.Errorf("create qdrant payload index %q for collection %q: %w", fieldName, collection, err)
	}
	return nil
}

func (store *Store) getCollectionInfo(ctx context.Context, name string) (collectionInfo, bool, error) {
	var response struct {
		Result collectionInfo `json:"result"`
	}
	path := "/collections/" + url.PathEscape(name)
	if err := store.do(ctx, http.MethodGet, path, nil, nil, &response); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return collectionInfo{}, false, nil
		}
		return collectionInfo{}, false, fmt.Errorf("get qdrant collection %q: %w", name, err)
	}
	return response.Result, true, nil
}

func validateCollection(specification ports.CollectionSpec, distance string, existing vectorParams) error {
	if existing.Size != specification.Dimensions {
		return fmt.Errorf("qdrant collection %q has dimension %d, expected %d", specification.Name, existing.Size, specification.Dimensions)
	}
	if !strings.EqualFold(existing.Distance, distance) {
		return fmt.Errorf("qdrant collection %q uses distance %q, expected %q", specification.Name, existing.Distance, distance)
	}
	return nil
}

func qdrantDistance(metric string) (string, error) {
	switch strings.ToLower(metric) {
	case "cosine":
		return "Cosine", nil
	case "dot":
		return "Dot", nil
	case "euclidean":
		return "Euclid", nil
	default:
		return "", fmt.Errorf("unsupported qdrant metric %q", metric)
	}
}
