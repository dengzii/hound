package mongodb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const definitionsCollection = "_collection_definitions"

var defaultFilterFields = []string{
	"metadata.content_type",
	"metadata.content_subtype",
	"metadata.chunk_role",
	"metadata.retrieval_intents",
	"metadata.language",
	"metadata.domain",
	"metadata.topics",
	"metadata.status",
	"metadata.version",
}

type Config struct {
	URI                     string
	Database                string
	CollectionPrefix        string
	SearchIndex             string
	Timeout                 time.Duration
	NumCandidatesMultiplier int
	AutoCreateIndex         bool
	FilterFields            []string
}

type Store struct {
	client                  *mongo.Client
	database                *mongo.Database
	collectionPrefix        string
	searchIndex             string
	timeout                 time.Duration
	numCandidatesMultiplier int
	autoCreateIndex         bool
	filterFields            []string
	collections             sync.Map
}

type collectionDefinition struct {
	Name       string `bson:"_id"`
	Logical    string `bson:"logical,omitempty"`
	Physical   string `bson:"physical"`
	Dimensions int    `bson:"dimensions"`
	Metric     string `bson:"metric"`
}

type storedRecord struct {
	ID             string         `bson:"_id"`
	DocumentID     string         `bson:"document_id"`
	ChunkID        string         `bson:"chunk_id"`
	ParentID       string         `bson:"parent_id"`
	RecordKind     string         `bson:"record_kind"`
	Vector         []float32      `bson:"vector"`
	Content        string         `bson:"content"`
	Metadata       map[string]any `bson:"metadata,omitempty"`
	ParentContent  string         `bson:"parent_content,omitempty"`
	ParentMetadata map[string]any `bson:"parent_metadata,omitempty"`
	Score          float64        `bson:"score,omitempty"`
}

var _ ports.VectorStore = (*Store)(nil)
var _ ports.VectorCollectionLister = (*Store)(nil)

func New(configValue Config) (*Store, error) {
	uri := strings.TrimSpace(configValue.URI)
	if uri == "" {
		return nil, fmt.Errorf("mongodb URI is required")
	}
	databaseName := strings.TrimSpace(configValue.Database)
	if databaseName == "" {
		return nil, fmt.Errorf("mongodb database is required")
	}
	if strings.ContainsAny(databaseName, "/\\. \"$") {
		return nil, fmt.Errorf("mongodb database %q contains unsupported characters", databaseName)
	}
	if configValue.Timeout <= 0 {
		return nil, fmt.Errorf("mongodb timeout must be greater than zero")
	}
	if configValue.NumCandidatesMultiplier <= 0 {
		configValue.NumCandidatesMultiplier = 10
	}
	searchIndex := strings.TrimSpace(configValue.SearchIndex)
	if searchIndex == "" {
		searchIndex = "vector_index"
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri).
		SetConnectTimeout(configValue.Timeout).
		SetServerSelectionTimeout(configValue.Timeout))
	if err != nil {
		return nil, fmt.Errorf("configure mongodb client: %w", err)
	}
	store := &Store{
		client:                  client,
		database:                client.Database(databaseName),
		collectionPrefix:        strings.TrimSpace(configValue.CollectionPrefix),
		searchIndex:             searchIndex,
		timeout:                 configValue.Timeout,
		numCandidatesMultiplier: configValue.NumCandidatesMultiplier,
		autoCreateIndex:         configValue.AutoCreateIndex,
		filterFields:            normalizeFilterFields(configValue.FilterFields),
	}
	ctx, cancel := context.WithTimeout(context.Background(), configValue.Timeout)
	defer cancel()
	if err := store.Ping(ctx); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return store, nil
}

func (store *Store) EnsureCollection(ctx context.Context, specification ports.CollectionSpec) error {
	name := strings.TrimSpace(specification.Name)
	if name == "" {
		return fmt.Errorf("mongodb collection name is required")
	}
	if specification.Dimensions <= 0 {
		return fmt.Errorf("mongodb collection dimensions must be greater than zero")
	}
	metric, similarity, err := mongoMetric(specification.Metric)
	if err != nil {
		return err
	}
	definition := collectionDefinition{
		Name:       physicalCollectionName(store.collectionPrefix, name),
		Logical:    name,
		Physical:   physicalCollectionName(store.collectionPrefix, name),
		Dimensions: specification.Dimensions,
		Metric:     metric,
	}
	definitions := store.database.Collection(definitionsCollection)
	_, err = definitions.UpdateOne(ctx, bson.D{{Key: "_id", Value: definition.Name}}, bson.D{{
		Key: "$setOnInsert", Value: definition,
	}}, options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("persist mongodb collection definition %q: %w", name, err)
	}
	var existing collectionDefinition
	if err := definitions.FindOne(ctx, bson.D{{Key: "_id", Value: definition.Name}}).Decode(&existing); err != nil {
		return fmt.Errorf("read mongodb collection definition %q: %w", name, err)
	}
	if existing.Physical != definition.Physical || existing.Dimensions != specification.Dimensions || existing.Metric != metric {
		return fmt.Errorf(
			"mongodb collection %q uses %d dimensions and %s metric, expected %d dimensions and %s metric",
			name, existing.Dimensions, existing.Metric, specification.Dimensions, metric,
		)
	}
	collection := store.database.Collection(existing.Physical)
	if _, err := collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "document_id", Value: 1}}},
		{Keys: bson.D{{Key: "record_kind", Value: 1}}},
	}); err != nil {
		return fmt.Errorf("prepare mongodb collection indexes %q: %w", name, err)
	}
	if store.autoCreateIndex {
		if err := store.ensureVectorSearchIndex(ctx, collection, specification.Dimensions, similarity); err != nil {
			return fmt.Errorf("prepare mongodb vector search index %q: %w", name, err)
		}
	}
	store.collections.Store(name, specification.Dimensions)
	return nil
}

func (store *Store) Collections(ctx context.Context) ([]string, error) {
	cursor, err := store.database.Collection(definitionsCollection).Find(ctx, bson.D{})
	if err != nil {
		return nil, fmt.Errorf("list mongodb collection definitions: %w", err)
	}
	defer cursor.Close(ctx)
	var definitions []collectionDefinition
	if err := cursor.All(ctx, &definitions); err != nil {
		return nil, fmt.Errorf("decode mongodb collection definitions: %w", err)
	}
	collections := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		if name := logicalCollectionName(store.collectionPrefix, definition); name != "" {
			collections = append(collections, name)
		}
	}
	sort.Strings(collections)
	return collections, nil
}

func (store *Store) ensureVectorSearchIndex(ctx context.Context, collection *mongo.Collection, dimensions int, similarity string) error {
	view := collection.SearchIndexes()
	cursor, err := view.List(ctx, options.SearchIndexes())
	if err != nil {
		return err
	}
	defer cursor.Close(ctx)
	var indexes []bson.M
	if err := cursor.All(ctx, &indexes); err != nil {
		return err
	}
	for _, index := range indexes {
		if name, _ := index["name"].(string); name == store.searchIndex {
			return nil
		}
	}
	fields := bson.A{bson.D{
		{Key: "type", Value: "vector"},
		{Key: "path", Value: "vector"},
		{Key: "numDimensions", Value: dimensions},
		{Key: "similarity", Value: similarity},
	}}
	for _, path := range append([]string{"record_kind", "document_id"}, store.filterFields...) {
		fields = append(fields, bson.D{{Key: "type", Value: "filter"}, {Key: "path", Value: path}})
	}
	_, err = view.CreateOne(ctx, mongo.SearchIndexModel{
		Definition: bson.D{{Key: "fields", Value: fields}},
		Options: options.SearchIndexes().
			SetName(store.searchIndex).
			SetType("vectorSearch"),
	})
	return err
}

func (store *Store) Upsert(ctx context.Context, collection string, records []ports.VectorRecord) error {
	if strings.TrimSpace(collection) == "" {
		return fmt.Errorf("mongodb collection name is required")
	}
	if len(records) == 0 {
		return nil
	}
	dimensionsValue, prepared := store.collections.Load(collection)
	if !prepared {
		return fmt.Errorf("mongodb collection %q has not been prepared", collection)
	}
	dimensions := dimensionsValue.(int)
	models := make([]mongo.WriteModel, 0, len(records))
	for _, record := range records {
		kind := record.Kind
		if kind == "" {
			kind = ports.VectorRecordChild
		}
		if err := validateRecord(record.ID, kind, record.Vector, dimensions); err != nil {
			return err
		}
		stored := storedRecord{
			ID: record.ID, DocumentID: record.DocumentID, ChunkID: record.ChunkID,
			ParentID: record.ParentID, RecordKind: string(kind), Vector: record.Vector,
			Content: record.Content, Metadata: record.Metadata,
			ParentContent: record.ParentContent, ParentMetadata: record.ParentMetadata,
		}
		models = append(models, mongo.NewReplaceOneModel().
			SetFilter(bson.D{{Key: "_id", Value: record.ID}}).
			SetReplacement(stored).
			SetUpsert(true))
	}
	_, err := store.collection(collection).BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false))
	if err != nil {
		return fmt.Errorf("upsert mongodb vector records: %w", err)
	}
	return nil
}

func (store *Store) Search(ctx context.Context, queryValue ports.VectorQuery) ([]domain.SearchHit, error) {
	if strings.TrimSpace(queryValue.Collection) == "" || len(queryValue.Vector) == 0 || queryValue.TopK <= 0 {
		return nil, fmt.Errorf("mongodb search requires collection, vector, and positive top_k")
	}
	if dimensionsValue, prepared := store.collections.Load(queryValue.Collection); !prepared {
		return nil, fmt.Errorf("mongodb collection %q has not been prepared", queryValue.Collection)
	} else if len(queryValue.Vector) != dimensionsValue.(int) {
		return nil, fmt.Errorf("mongodb query vector has %d dimensions, expected %d", len(queryValue.Vector), dimensionsValue.(int))
	}
	filter, err := mongoVectorFilter(queryValue.Filter, queryValue.RecordKind, queryValue.DocumentIDs)
	if err != nil {
		return nil, err
	}
	stage := bson.D{
		{Key: "index", Value: store.searchIndex},
		{Key: "path", Value: "vector"},
		{Key: "queryVector", Value: queryValue.Vector},
		{Key: "numCandidates", Value: max(queryValue.TopK*store.numCandidatesMultiplier, queryValue.TopK)},
		{Key: "limit", Value: queryValue.TopK},
	}
	if len(filter) > 0 {
		stage = append(stage, bson.E{Key: "filter", Value: filter})
	}
	pipeline := mongo.Pipeline{
		bson.D{{Key: "$vectorSearch", Value: stage}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "score", Value: bson.D{{Key: "$meta", Value: "vectorSearchScore"}}}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "vector", Value: 0}}}},
	}
	if queryValue.MinScore != 0 {
		pipeline = append(pipeline, bson.D{{Key: "$match", Value: bson.D{{Key: "score", Value: bson.D{{Key: "$gte", Value: queryValue.MinScore}}}}}})
	}
	cursor, err := store.collection(queryValue.Collection).Aggregate(ctx, pipeline)
	if err != nil {
		return nil, fmt.Errorf("search mongodb vectors: %w", err)
	}
	defer cursor.Close(ctx)
	var records []storedRecord
	if err := cursor.All(ctx, &records); err != nil {
		return nil, fmt.Errorf("decode mongodb vector results: %w", err)
	}
	return searchHits(records), nil
}

func (store *Store) Get(ctx context.Context, collection string, ids []string) ([]domain.SearchHit, error) {
	if strings.TrimSpace(collection) == "" {
		return nil, fmt.Errorf("mongodb collection name is required")
	}
	if len(ids) == 0 {
		return []domain.SearchHit{}, nil
	}
	cursor, err := store.collection(collection).Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}, options.Find().SetProjection(bson.D{{Key: "vector", Value: 0}}))
	if err != nil {
		return nil, fmt.Errorf("get mongodb vector records: %w", err)
	}
	defer cursor.Close(ctx)
	var records []storedRecord
	if err := cursor.All(ctx, &records); err != nil {
		return nil, fmt.Errorf("decode mongodb vector records: %w", err)
	}
	return searchHits(records), nil
}

func (store *Store) List(ctx context.Context, queryValue ports.VectorListQuery) (ports.VectorRecordPage, error) {
	if strings.TrimSpace(queryValue.Collection) == "" || queryValue.Limit <= 0 {
		return ports.VectorRecordPage{}, fmt.Errorf("mongodb list requires collection and positive limit")
	}
	filter := bson.D{}
	if cursor := strings.TrimSpace(queryValue.Cursor); cursor != "" {
		filter = append(filter, bson.E{Key: "_id", Value: bson.D{{Key: "$gt", Value: cursor}}})
	}
	if queryValue.RecordKind != "" {
		if err := validateRecordKind(queryValue.RecordKind); err != nil {
			return ports.VectorRecordPage{}, err
		}
		filter = append(filter, bson.E{Key: "record_kind", Value: string(queryValue.RecordKind)})
	}
	if documentID := strings.TrimSpace(queryValue.DocumentID); documentID != "" {
		filter = append(filter, bson.E{Key: "document_id", Value: documentID})
	}
	findOptions := options.Find().
		SetSort(bson.D{{Key: "_id", Value: 1}}).
		SetLimit(int64(queryValue.Limit + 1)).
		SetProjection(bson.D{{Key: "vector", Value: 0}})
	cursor, err := store.collection(queryValue.Collection).Find(ctx, filter, findOptions)
	if err != nil {
		return ports.VectorRecordPage{}, fmt.Errorf("list mongodb vector records: %w", err)
	}
	defer cursor.Close(ctx)
	var records []storedRecord
	if err := cursor.All(ctx, &records); err != nil {
		return ports.VectorRecordPage{}, fmt.Errorf("decode mongodb vector record page: %w", err)
	}
	page := ports.VectorRecordPage{Records: make([]ports.VectorRecord, 0, min(len(records), queryValue.Limit))}
	for index, record := range records {
		if index == queryValue.Limit {
			page.NextCursor = records[index-1].ID
			break
		}
		page.Records = append(page.Records, vectorRecord(record))
	}
	return page, nil
}

func (store *Store) Delete(ctx context.Context, selector ports.DeleteSelector) error {
	if strings.TrimSpace(selector.Collection) == "" {
		return fmt.Errorf("mongodb collection name is required")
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
		return fmt.Errorf("mongodb delete requires exactly one selector")
	}
	var filter any
	switch {
	case len(selector.IDs) > 0:
		filter = bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: selector.IDs}}}}
	case len(selector.DocumentIDs) > 0:
		filter = bson.D{{Key: "document_id", Value: bson.D{{Key: "$in", Value: selector.DocumentIDs}}}}
	default:
		value, err := mongoMetadataFilter(selector.Filter)
		if err != nil {
			return err
		}
		filter = value
	}
	if _, err := store.collection(selector.Collection).DeleteMany(ctx, filter); err != nil {
		return fmt.Errorf("delete mongodb vector records: %w", err)
	}
	return nil
}

func (store *Store) Ping(ctx context.Context) error {
	if err := store.client.Ping(ctx, nil); err != nil {
		return fmt.Errorf("ping mongodb: %w", err)
	}
	return nil
}

func (store *Store) Stats(ctx context.Context, collection string) (ports.VectorStoreStats, error) {
	count, err := store.collection(collection).CountDocuments(ctx, bson.D{})
	if err != nil {
		return ports.VectorStoreStats{}, fmt.Errorf("count mongodb vector records: %w", err)
	}
	status := "missing_index"
	indexed := uint64(0)
	view := store.collection(collection).SearchIndexes()
	cursor, err := view.List(ctx, options.SearchIndexes().SetName(store.searchIndex))
	if err != nil {
		return ports.VectorStoreStats{}, fmt.Errorf("inspect mongodb vector search index: %w", err)
	}
	defer cursor.Close(ctx)
	var indexes []struct {
		Name      string `bson:"name"`
		Status    string `bson:"status"`
		Queryable bool   `bson:"queryable"`
	}
	if err := cursor.All(ctx, &indexes); err != nil {
		return ports.VectorStoreStats{}, fmt.Errorf("decode mongodb vector search index: %w", err)
	}
	for _, index := range indexes {
		if index.Name != store.searchIndex {
			continue
		}
		status = strings.ToLower(strings.TrimSpace(index.Status))
		if status == "" {
			status = "building"
		}
		if index.Queryable {
			status = "healthy"
			indexed = uint64(count)
		}
		break
	}
	segments := uint64(0)
	if count > 0 {
		segments = 1
	}
	return ports.VectorStoreStats{Status: status, PointsCount: uint64(count), IndexedVectorsCount: indexed, SegmentsCount: segments}, nil
}

func (store *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), store.timeout)
	defer cancel()
	return store.client.Disconnect(ctx)
}

func (store *Store) collection(logical string) *mongo.Collection {
	return store.database.Collection(physicalCollectionName(store.collectionPrefix, logical))
}

func physicalCollectionName(prefix, logical string) string {
	logical = strings.TrimSpace(logical)
	source := strings.TrimSpace(prefix) + logical
	var result strings.Builder
	changed := false
	for _, value := range source {
		if value == '_' || value == '-' || value >= '0' && value <= '9' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' {
			result.WriteRune(value)
		} else {
			result.WriteByte('_')
			changed = true
		}
	}
	name := result.String()
	if changed || len(name) > 80 {
		hash := sha256.Sum256([]byte(source))
		name = string([]byte(name)[:min(len(name), 64)]) + "_" + hex.EncodeToString(hash[:6])
	}
	return name
}

func logicalCollectionName(prefix string, definition collectionDefinition) string {
	if logical := strings.TrimSpace(definition.Logical); logical != "" {
		return logical
	}
	physical := strings.TrimSpace(definition.Physical)
	prefix = strings.TrimSpace(prefix)
	if prefix != "" && strings.HasPrefix(physical, prefix) {
		return strings.TrimPrefix(physical, prefix)
	}
	return physical
}

func mongoMetric(metric string) (string, string, error) {
	switch strings.ToLower(strings.TrimSpace(metric)) {
	case "cosine":
		return "cosine", "cosine", nil
	case "dot":
		return "dot", "dotProduct", nil
	case "euclidean":
		return "euclidean", "euclidean", nil
	default:
		return "", "", fmt.Errorf("unsupported mongodb vector metric %q", metric)
	}
}

func validateRecord(id string, kind ports.VectorRecordKind, vector []float32, dimensions int) error {
	if strings.TrimSpace(id) == "" || len(vector) == 0 {
		return fmt.Errorf("mongodb vector record requires ID and vector")
	}
	if len(vector) != dimensions {
		return fmt.Errorf("mongodb vector record %q has %d dimensions, expected %d", id, len(vector), dimensions)
	}
	return validateRecordKind(kind)
}

func validateRecordKind(kind ports.VectorRecordKind) error {
	switch kind {
	case "", ports.VectorRecordChild, ports.VectorRecordParent, ports.VectorRecordSummary:
		return nil
	default:
		return fmt.Errorf("unsupported mongodb vector record kind %q", kind)
	}
}

func mongoVectorFilter(filter domain.Filter, kind ports.VectorRecordKind, documentIDs []string) (bson.D, error) {
	result, err := mongoMetadataFilter(filter)
	if err != nil {
		return nil, err
	}
	if kind != "" {
		if err := validateRecordKind(kind); err != nil {
			return nil, err
		}
		result = append(result, bson.E{Key: "record_kind", Value: string(kind)})
	}
	if len(documentIDs) > 0 {
		result = append(result, bson.E{Key: "document_id", Value: bson.D{{Key: "$in", Value: documentIDs}}})
	}
	return result, nil
}

func mongoMetadataFilter(filter domain.Filter) (bson.D, error) {
	result := bson.D{}
	if err := appendMongoFilter(&result, "metadata", map[string]any(filter)); err != nil {
		return nil, err
	}
	return result, nil
}

func appendMongoFilter(result *bson.D, prefix string, values map[string]any) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.TrimSpace(key) == "" || strings.HasPrefix(key, "$") || strings.Contains(key, ".") {
			return fmt.Errorf("mongodb filter key %q is invalid", key)
		}
		path := prefix + "." + key
		switch value := values[key].(type) {
		case map[string]any:
			if err := appendMongoFilter(result, path, value); err != nil {
				return err
			}
		case domain.Filter:
			if err := appendMongoFilter(result, path, map[string]any(value)); err != nil {
				return err
			}
		default:
			condition, err := mongoCondition(value)
			if err != nil {
				return fmt.Errorf("mongodb filter %q: %w", path, err)
			}
			*result = append(*result, bson.E{Key: path, Value: condition})
		}
	}
	return nil
}

func mongoCondition(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	if number, ok := value.(json.Number); ok {
		if integer, err := number.Int64(); err == nil {
			return integer, nil
		}
		parsed, err := number.Float64()
		if err != nil {
			return nil, err
		}
		return parsed, nil
	}
	typeValue := reflect.ValueOf(value)
	if typeValue.Kind() == reflect.Slice || typeValue.Kind() == reflect.Array {
		if typeValue.Len() == 0 {
			return nil, fmt.Errorf("list must not be empty")
		}
		items := make(bson.A, 0, typeValue.Len())
		for index := 0; index < typeValue.Len(); index++ {
			item, err := mongoCondition(typeValue.Index(index).Interface())
			if err != nil {
				return nil, err
			}
			if reflected := reflect.ValueOf(item); reflected.IsValid() && (reflected.Kind() == reflect.Map || reflected.Kind() == reflect.Slice || reflected.Kind() == reflect.Array) {
				return nil, fmt.Errorf("nested list values are unsupported")
			}
			items = append(items, item)
		}
		return bson.D{{Key: "$in", Value: items}}, nil
	}
	switch typeValue.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return value, nil
	default:
		return nil, fmt.Errorf("unsupported value type %T", value)
	}
}

func normalizeFilterFields(values []string) []string {
	seen := make(map[string]struct{})
	result := make([]string, 0, len(defaultFilterFields)+len(values))
	for _, value := range append(append([]string(nil), defaultFilterFields...), values...) {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if !strings.HasPrefix(value, "metadata.") {
			value = "metadata." + value
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func searchHits(records []storedRecord) []domain.SearchHit {
	result := make([]domain.SearchHit, len(records))
	for index, record := range records {
		result[index] = domain.SearchHit{
			ID: record.ID, DocumentID: record.DocumentID, ChunkID: record.ChunkID,
			ParentID: record.ParentID, RecordKind: record.RecordKind, Score: record.Score,
			Content: record.Content, Metadata: record.Metadata,
			ParentContent: record.ParentContent, ParentMetadata: record.ParentMetadata,
		}
		if record.Metadata != nil {
			result[index].URI, _ = record.Metadata["uri"].(string)
		}
	}
	return result
}

func vectorRecord(record storedRecord) ports.VectorRecord {
	return ports.VectorRecord{ID: record.ID, DocumentID: record.DocumentID, ChunkID: record.ChunkID, ParentID: record.ParentID, Kind: ports.VectorRecordKind(record.RecordKind), Content: record.Content, Metadata: record.Metadata, ParentContent: record.ParentContent, ParentMetadata: record.ParentMetadata}
}
