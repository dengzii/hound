package bleveindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	bleve "github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/index/scorch"
	"github.com/blevesearch/bleve/v2/search/query"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	contentField                 = "content"
	documentIDField              = "document_id"
	chunkIDField                 = "chunk_id"
	parentIDField                = "parent_id"
	metadataJSONField            = "metadata_json"
	filterTokensField            = "filter_tokens"
	matchingIDsPageSize          = 1024
	scorchAsyncErrorCallbackName = "hound-lexical"
)

type Config struct {
	Path                      string
	PersisterNapUnderNumFiles int
}

type Store struct {
	root                      string
	persisterNapUnderNumFiles int

	lifecycleMu sync.Mutex
	closed      bool
	active      sync.WaitGroup

	indexesMu sync.Mutex
	indexes   map[string]bleve.Index

	writeMu sync.Mutex
}

type storedRecord struct {
	DocumentID   string   `json:"document_id"`
	ChunkID      string   `json:"chunk_id"`
	ParentID     string   `json:"parent_id"`
	Content      string   `json:"content"`
	MetadataJSON string   `json:"metadata_json"`
	FilterTokens []string `json:"filter_tokens"`
}

var _ ports.LexicalIndex = (*Store)(nil)

var registerScorchCallbacks sync.Once

func New(config Config) (*Store, error) {
	root := strings.TrimSpace(config.Path)
	if root == "" {
		return nil, fmt.Errorf("bleve lexical index path is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve bleve lexical index path: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create bleve lexical index path: %w", err)
	}
	if config.PersisterNapUnderNumFiles < 0 {
		return nil, fmt.Errorf("bleve persister nap file threshold cannot be negative")
	}
	registerScorchCallbacks.Do(func() {
		scorch.RegistryAsyncErrorCallbacks[scorchAsyncErrorCallbackName] = func(err error, path string) {
			slog.Error("Bleve async error", "path", path, "error", err)
		}
	})
	return &Store{
		root:                      absRoot,
		persisterNapUnderNumFiles: config.PersisterNapUnderNumFiles,
		indexes:                   make(map[string]bleve.Index),
	}, nil
}

func (store *Store) Upsert(ctx context.Context, collection string, records []ports.LexicalRecord) error {
	release, err := store.acquire()
	if err != nil {
		return err
	}
	defer release()
	store.writeMu.Lock()
	defer store.writeMu.Unlock()
	if len(records) == 0 {
		return nil
	}
	index, err := store.collection(collection, true)
	if err != nil {
		return err
	}
	batch := index.NewBatch()
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, stored, err := prepareStoredRecord(record)
		if err != nil {
			return err
		}
		if err := batch.Index(id, stored); err != nil {
			return fmt.Errorf("prepare bleve lexical record %q: %w", id, err)
		}
	}
	if err := index.Batch(batch); err != nil {
		return fmt.Errorf("store bleve lexical records: %w", err)
	}
	return nil
}

func (store *Store) Replace(ctx context.Context, collection string, documentIDs []string, records []ports.LexicalRecord) error {
	release, err := store.acquire()
	if err != nil {
		return err
	}
	defer release()
	store.writeMu.Lock()
	defer store.writeMu.Unlock()
	searchQuery, targetDocuments, err := documentIDsQuery(documentIDs)
	if err != nil {
		return err
	}
	index, err := store.collection(collection, len(records) > 0)
	if err != nil || index == nil {
		return err
	}
	ids, err := matchingIDs(ctx, index, searchQuery, nil)
	if err != nil {
		return err
	}
	batch := index.NewBatch()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch.Delete(id)
	}
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		documentID := strings.TrimSpace(record.DocumentID)
		if _, exists := targetDocuments[documentID]; !exists {
			return fmt.Errorf("bleve lexical replacement record %q has document ID %q outside the replacement set", strings.TrimSpace(record.ID), documentID)
		}
		id, stored, err := prepareStoredRecord(record)
		if err != nil {
			return err
		}
		if err := batch.Index(id, stored); err != nil {
			return fmt.Errorf("prepare bleve lexical replacement record %q: %w", id, err)
		}
	}
	if batch.Size() == 0 {
		return nil
	}
	if err := index.Batch(batch); err != nil {
		return fmt.Errorf("replace bleve lexical records: %w", err)
	}
	return nil
}

func (store *Store) Search(ctx context.Context, lexicalQuery ports.LexicalQuery) ([]domain.SearchHit, error) {
	release, err := store.acquire()
	if err != nil {
		return nil, err
	}
	defer release()
	queryText := strings.TrimSpace(lexicalQuery.Query)
	if queryText == "" {
		return nil, fmt.Errorf("bleve lexical search query is required")
	}
	if lexicalQuery.TopK <= 0 {
		return nil, fmt.Errorf("bleve lexical search top_k must be greater than zero")
	}
	index, err := store.collection(lexicalQuery.Collection, false)
	if err != nil || index == nil {
		return []domain.SearchHit{}, err
	}
	docCount, err := index.DocCount()
	if err != nil {
		return nil, fmt.Errorf("count bleve lexical records: %w", err)
	}
	if docCount == 0 {
		return []domain.SearchHit{}, nil
	}

	contentQuery := bleve.NewMatchQuery(queryText)
	contentQuery.SetField(contentField)
	filterQuery, requiresFullScan, err := metadataFilterQuery(lexicalQuery.Filter)
	if err != nil {
		return nil, err
	}
	var searchQuery query.Query = contentQuery
	if filterQuery != nil {
		combined := bleve.NewBooleanQuery()
		combined.AddMust(contentQuery, filterQuery)
		searchQuery = combined
	}
	size := lexicalQuery.TopK
	if requiresFullScan {
		size = boundedSearchSize(docCount)
	}
	request := bleve.NewSearchRequestOptions(searchQuery, size, 0, false)
	request.Fields = []string{documentIDField, chunkIDField, parentIDField, contentField, metadataJSONField}
	request.SortBy([]string{"-_score", "_id"})
	result, err := index.SearchInContext(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("search bleve lexical index: %w", err)
	}

	hits := make([]domain.SearchHit, 0, min(lexicalQuery.TopK, len(result.Hits)))
	for _, match := range result.Hits {
		metadata, err := decodeStoredMetadata(match.Fields[metadataJSONField])
		if err != nil {
			return nil, fmt.Errorf("decode bleve lexical record %q metadata: %w", match.ID, err)
		}
		if !metadataMatchesFilter(metadata, lexicalQuery.Filter) {
			continue
		}
		hit := domain.SearchHit{
			ID:         match.ID,
			DocumentID: storedString(match.Fields[documentIDField]),
			ChunkID:    storedString(match.Fields[chunkIDField]),
			ParentID:   storedString(match.Fields[parentIDField]),
			Score:      match.Score,
			Content:    storedString(match.Fields[contentField]),
			Metadata:   metadata,
			RecordKind: string(ports.VectorRecordChild),
		}
		if hit.Metadata != nil {
			hit.URI, _ = hit.Metadata["uri"].(string)
		}
		hits = append(hits, hit)
		if len(hits) == lexicalQuery.TopK {
			break
		}
	}
	return hits, nil
}

func (store *Store) Delete(ctx context.Context, selector ports.DeleteSelector) error {
	release, err := store.acquire()
	if err != nil {
		return err
	}
	defer release()
	store.writeMu.Lock()
	defer store.writeMu.Unlock()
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
		return fmt.Errorf("bleve lexical delete requires exactly one selector: ids, document_ids, or filter")
	}
	index, err := store.collection(selector.Collection, false)
	if err != nil || index == nil {
		return err
	}
	ids := selector.IDs
	if len(selector.DocumentIDs) > 0 {
		documentQuery, _, queryErr := documentIDsQuery(selector.DocumentIDs)
		if queryErr != nil {
			return queryErr
		}
		ids, err = matchingIDs(ctx, index, documentQuery, nil)
		if err != nil {
			return err
		}
	} else if len(selector.Filter) > 0 {
		filterQuery, _, filterErr := metadataFilterQuery(selector.Filter)
		if filterErr != nil {
			return filterErr
		}
		if filterQuery == nil {
			filterQuery = bleve.NewMatchAllQuery()
		}
		ids, err = matchingIDs(ctx, index, filterQuery, selector.Filter)
		if err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	batch := index.NewBatch()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("bleve lexical delete IDs cannot be empty")
		}
		batch.Delete(id)
	}
	if err := index.Batch(batch); err != nil {
		return fmt.Errorf("delete bleve lexical records: %w", err)
	}
	return nil
}

func (store *Store) Ping(context.Context) error {
	release, err := store.acquire()
	if err != nil {
		return err
	}
	defer release()
	info, err := os.Stat(store.root)
	if err != nil {
		return fmt.Errorf("stat bleve lexical index path: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("bleve lexical index path is not a directory")
	}
	return nil
}

func (store *Store) Close() error {
	store.lifecycleMu.Lock()
	if store.closed {
		store.lifecycleMu.Unlock()
		return nil
	}
	store.closed = true
	store.lifecycleMu.Unlock()
	store.active.Wait()

	store.indexesMu.Lock()
	defer store.indexesMu.Unlock()
	var result error
	for collection, index := range store.indexes {
		result = errors.Join(result, index.Close())
		delete(store.indexes, collection)
	}
	return result
}

func (store *Store) acquire() (func(), error) {
	store.lifecycleMu.Lock()
	defer store.lifecycleMu.Unlock()
	if store.closed {
		return nil, fmt.Errorf("bleve lexical index is closed")
	}
	store.active.Add(1)
	return store.active.Done, nil
}

func (store *Store) collection(name string, create bool) (bleve.Index, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("bleve lexical collection is required")
	}
	store.indexesMu.Lock()
	defer store.indexesMu.Unlock()
	if index := store.indexes[name]; index != nil {
		return index, nil
	}
	path := filepath.Join(store.root, collectionDirectory(name))
	_, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) && !create {
		return nil, nil
	}
	var (
		index bleve.Index
		err   error
	)
	runtimeConfig := store.runtimeConfig()
	if statErr == nil {
		index, err = bleve.OpenUsing(path, runtimeConfig)
	} else if errors.Is(statErr, os.ErrNotExist) {
		index, err = bleve.NewUsing(path, indexMapping(), bleve.Config.DefaultIndexType, bleve.Config.DefaultKVStore, runtimeConfig)
	} else {
		return nil, fmt.Errorf("inspect bleve lexical collection %q: %w", name, statErr)
	}
	if err != nil {
		return nil, fmt.Errorf("open bleve lexical collection %q: %w", name, err)
	}
	store.indexes[name] = index
	return index, nil
}

func (store *Store) runtimeConfig() map[string]interface{} {
	config := map[string]interface{}{
		"asyncErrorCallbackName": scorchAsyncErrorCallbackName,
	}
	if store.persisterNapUnderNumFiles > 0 {
		config["scorchPersisterOptions"] = map[string]interface{}{
			"PersisterNapUnderNumFiles": store.persisterNapUnderNumFiles,
		}
	}
	return config
}

func collectionDirectory(collection string) string {
	hash := sha256.Sum256([]byte(collection))
	return hex.EncodeToString(hash[:])
}

func boundedSearchSize(count uint64) int {
	maxInt := uint64(^uint(0) >> 1)
	if count > maxInt {
		return int(maxInt)
	}
	return int(count)
}

func matchingIDs(ctx context.Context, index bleve.Index, searchQuery query.Query, filter domain.Filter) ([]string, error) {
	request := bleve.NewSearchRequestOptions(searchQuery, matchingIDsPageSize, 0, false)
	request.SortBy([]string{"_id"})
	if len(filter) > 0 {
		request.Fields = []string{metadataJSONField}
	}
	ids := make([]string, 0, matchingIDsPageSize)
	for {
		result, err := index.SearchInContext(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("find bleve lexical records for deletion: %w", err)
		}
		for _, match := range result.Hits {
			if len(filter) > 0 {
				metadata, err := decodeStoredMetadata(match.Fields[metadataJSONField])
				if err != nil {
					return nil, fmt.Errorf("decode bleve lexical record %q metadata: %w", match.ID, err)
				}
				if !metadataMatchesFilter(metadata, filter) {
					continue
				}
			}
			ids = append(ids, match.ID)
		}
		if len(result.Hits) < matchingIDsPageSize {
			return ids, nil
		}
		last := result.Hits[len(result.Hits)-1]
		if len(last.Sort) != 1 {
			return nil, fmt.Errorf("page bleve lexical records for deletion: expected one sort key, got %d", len(last.Sort))
		}
		request.SetSearchAfter(append([]string(nil), last.Sort...))
	}
}

func documentIDsQuery(documentIDs []string) (query.Query, map[string]struct{}, error) {
	if len(documentIDs) == 0 {
		return nil, nil, fmt.Errorf("bleve lexical document IDs are required")
	}
	queries := make([]query.Query, 0, len(documentIDs))
	targets := make(map[string]struct{}, len(documentIDs))
	for _, documentID := range documentIDs {
		documentID = strings.TrimSpace(documentID)
		if documentID == "" {
			return nil, nil, fmt.Errorf("bleve lexical document IDs cannot be empty")
		}
		if _, exists := targets[documentID]; exists {
			continue
		}
		targets[documentID] = struct{}{}
		termQuery := bleve.NewTermQuery(documentID)
		termQuery.SetField(documentIDField)
		queries = append(queries, termQuery)
	}
	return bleve.NewDisjunctionQuery(queries...), targets, nil
}

func prepareStoredRecord(record ports.LexicalRecord) (string, storedRecord, error) {
	id := strings.TrimSpace(record.ID)
	if id == "" {
		return "", storedRecord{}, fmt.Errorf("bleve lexical record ID is required")
	}
	if strings.TrimSpace(record.Content) == "" {
		return "", storedRecord{}, fmt.Errorf("bleve lexical record %q content is required", id)
	}
	metadataJSON, err := json.Marshal(record.Metadata)
	if err != nil {
		return "", storedRecord{}, fmt.Errorf("encode bleve lexical record %q metadata: %w", id, err)
	}
	return id, storedRecord{
		DocumentID:   strings.TrimSpace(record.DocumentID),
		ChunkID:      strings.TrimSpace(record.ChunkID),
		ParentID:     strings.TrimSpace(record.ParentID),
		Content:      record.Content,
		MetadataJSON: string(metadataJSON),
		FilterTokens: metadataFilterTokens(record.Metadata),
	}, nil
}

func storedString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []string:
		if len(typed) > 0 {
			return typed[0]
		}
	case []any:
		if len(typed) > 0 {
			return storedString(typed[0])
		}
	}
	return ""
}

func decodeStoredMetadata(value any) (map[string]any, error) {
	encoded := storedString(value)
	if encoded == "" || encoded == "null" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.UseNumber()
	var metadata map[string]any
	if err := decoder.Decode(&metadata); err != nil {
		return nil, err
	}
	return metadata, nil
}
