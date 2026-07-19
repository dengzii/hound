package chromem

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	chromemdb "github.com/philippgille/chromem-go"

	"github.com/dengzii/hound/internal/ports"
)

const (
	collectionDimensionsKey = "_system.dimensions"
	collectionMetricKey     = "_system.metric"
)

type Config struct {
	Path string
}

type collectionState struct {
	collection *chromemdb.Collection
	definition collectionDefinition
	mu         sync.RWMutex
}

type Store struct {
	path        string
	db          *chromemdb.DB
	mu          sync.RWMutex
	collections map[string]*collectionState
	definitions map[string]collectionDefinition
	closed      bool
}

var _ ports.VectorStore = (*Store)(nil)
var _ ports.VectorCollectionLister = (*Store)(nil)

func New(config Config) (*Store, error) {
	path := strings.TrimSpace(config.Path)
	if path == "" {
		return nil, fmt.Errorf("chromem path is required")
	}
	absolutePath, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("resolve chromem path: %w", err)
	}
	database, err := chromemdb.NewPersistentDB(absolutePath, false)
	if err != nil {
		return nil, fmt.Errorf("open chromem database: %w", err)
	}
	definitions, err := loadCollectionDefinitions(absolutePath)
	if err != nil {
		return nil, err
	}
	return &Store{
		path:        absolutePath,
		db:          database,
		collections: make(map[string]*collectionState),
		definitions: definitions,
	}, nil
}

func (store *Store) EnsureCollection(ctx context.Context, specification ports.CollectionSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	definition, err := newCollectionDefinition(specification)
	if err != nil {
		return err
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed {
		return fmt.Errorf("chromem store is closed")
	}
	if state, exists := store.collections[specification.Name]; exists {
		return validateCollectionDefinition(specification.Name, definition, state.definition)
	}

	existingDefinition, definitionExists := store.definitions[specification.Name]
	if definitionExists {
		if err := validateCollectionDefinition(specification.Name, definition, existingDefinition); err != nil {
			return err
		}
	}

	collection := store.db.GetCollection(specification.Name, suppliedEmbeddingsOnly)
	created := false
	if collection == nil {
		collection, err = store.db.CreateCollection(specification.Name, map[string]string{
			collectionDimensionsKey: strconv.Itoa(definition.Dimensions),
			collectionMetricKey:     definition.Metric,
		}, suppliedEmbeddingsOnly)
		if err != nil {
			return fmt.Errorf("create chromem collection %q: %w", specification.Name, err)
		}
		created = true
	} else if !definitionExists {
		if err := validateExistingCollection(ctx, collection, definition); err != nil {
			return fmt.Errorf("validate chromem collection %q: %w", specification.Name, err)
		}
	}

	if !definitionExists {
		store.definitions[specification.Name] = definition
		if err := writeCollectionDefinitions(store.path, store.definitions); err != nil {
			delete(store.definitions, specification.Name)
			if created {
				rollbackErr := store.db.DeleteCollection(specification.Name)
				return errors.Join(err, rollbackErr)
			}
			return err
		}
	}
	store.collections[specification.Name] = &collectionState{
		collection: collection,
		definition: definition,
	}
	return nil
}

func (store *Store) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	if store.closed {
		return fmt.Errorf("chromem store is closed")
	}
	info, err := os.Stat(store.path)
	if err != nil {
		return fmt.Errorf("access chromem database: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("chromem path is not a directory: %s", store.path)
	}
	return nil
}

func (store *Store) Collections(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	if store.closed {
		return nil, fmt.Errorf("chromem store is closed")
	}
	collections := make([]string, 0, len(store.definitions))
	for name := range store.definitions {
		collections = append(collections, name)
	}
	sort.Strings(collections)
	return collections, nil
}

func (store *Store) Stats(ctx context.Context, collection string) (ports.VectorStoreStats, error) {
	state, release, err := store.collection(collection)
	if err != nil {
		return ports.VectorStoreStats{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return ports.VectorStoreStats{}, err
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	count := uint64(state.collection.Count())
	return ports.VectorStoreStats{
		Status:              "healthy",
		PointsCount:         count,
		IndexedVectorsCount: count,
		SegmentsCount:       1,
	}, nil
}

func (store *Store) Close() error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.closed = true
	return nil
}

func (store *Store) collection(name string) (*collectionState, func(), error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil, fmt.Errorf("chromem collection name is required")
	}
	store.mu.RLock()
	if store.closed {
		store.mu.RUnlock()
		return nil, nil, fmt.Errorf("chromem store is closed")
	}
	state, exists := store.collections[name]
	if !exists {
		store.mu.RUnlock()
		return nil, nil, fmt.Errorf("chromem collection %q is not initialized", name)
	}
	return state, store.mu.RUnlock, nil
}

func newCollectionDefinition(specification ports.CollectionSpec) (collectionDefinition, error) {
	if strings.TrimSpace(specification.Name) == "" {
		return collectionDefinition{}, fmt.Errorf("chromem collection name is required")
	}
	if specification.Dimensions <= 0 {
		return collectionDefinition{}, fmt.Errorf("chromem collection dimensions must be greater than zero")
	}
	metric := strings.ToLower(strings.TrimSpace(specification.Metric))
	if metric != "cosine" {
		return collectionDefinition{}, fmt.Errorf("chromem only supports cosine distance, got %q", specification.Metric)
	}
	return collectionDefinition{Dimensions: specification.Dimensions, Metric: metric}, nil
}

func validateCollectionDefinition(name string, expected, actual collectionDefinition) error {
	if actual.Dimensions != expected.Dimensions {
		return fmt.Errorf("chromem collection %q has dimension %d, expected %d", name, actual.Dimensions, expected.Dimensions)
	}
	if actual.Metric != expected.Metric {
		return fmt.Errorf("chromem collection %q uses metric %q, expected %q", name, actual.Metric, expected.Metric)
	}
	return nil
}

func validateExistingCollection(ctx context.Context, collection *chromemdb.Collection, definition collectionDefinition) error {
	if collection.Count() == 0 {
		return nil
	}
	_, err := collection.QueryEmbedding(ctx, probeVector(definition.Dimensions), 1, nil, nil)
	return err
}

func probeVector(dimensions int) []float32 {
	vector := make([]float32, dimensions)
	vector[0] = 1
	return vector
}

func suppliedEmbeddingsOnly(context.Context, string) ([]float32, error) {
	return nil, fmt.Errorf("chromem requires caller-supplied embeddings")
}
