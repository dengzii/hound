package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const checkpointVersion = 2

type importCheckpoint struct {
	Version                  int       `json:"version"`
	Dataset                  string    `json:"dataset"`
	Source                   string    `json:"source"`
	StartPart                int       `json:"start_part"`
	PartCount                int       `json:"part_count"`
	InitialSkipRows          int64     `json:"initial_skip_rows"`
	NextSkipRows             int64     `json:"next_skip_rows"`
	CompletedDocuments       int64     `json:"completed_documents"`
	CompletedBatches         int64     `json:"completed_batches"`
	DatasetComplete          bool      `json:"dataset_complete"`
	DeferredIndexing         bool      `json:"deferred_indexing,omitempty"`
	QdrantCollection         string    `json:"qdrant_collection,omitempty"`
	RestoreIndexingThreshold int       `json:"restore_indexing_threshold,omitempty"`
	UpdatedAt                time.Time `json:"updated_at"`
}

type batchCheckpoint struct {
	RowsRead  int64
	Documents int
}

type checkpointManager struct {
	path          string
	state         importCheckpoint
	expectedBatch int
	pending       map[int]batchCheckpoint
	mu            sync.Mutex
}

func openCheckpoint(config importConfig) (*checkpointManager, importCheckpoint, error) {
	path := strings.TrimSpace(config.CheckpointFile)
	if path == "" || config.DryRun {
		return nil, importCheckpoint{NextSkipRows: config.SkipRows}, nil
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, importCheckpoint{}, fmt.Errorf("resolve checkpoint file: %w", err)
	}
	state := importCheckpoint{
		Version:          checkpointVersion,
		Dataset:          datasetName,
		Source:           checkpointSource(config),
		StartPart:        config.StartPart,
		PartCount:        config.PartCount,
		InitialSkipRows:  config.SkipRows,
		NextSkipRows:     config.SkipRows,
		DeferredIndexing: config.DeferIndexing,
	}
	if config.DeferIndexing {
		state.QdrantCollection = strings.TrimSpace(config.QdrantCollection)
		state.RestoreIndexingThreshold = config.RestoreIndexingThreshold
	}
	encoded, err := os.ReadFile(absolutePath)
	if err == nil {
		var loaded importCheckpoint
		if err := json.Unmarshal(encoded, &loaded); err != nil {
			return nil, importCheckpoint{}, fmt.Errorf("decode checkpoint file: %w", err)
		}
		if loaded.Version == 1 {
			loaded.Version = checkpointVersion
			loaded.DeferredIndexing = config.DeferIndexing
			if config.DeferIndexing {
				loaded.QdrantCollection = strings.TrimSpace(config.QdrantCollection)
				loaded.RestoreIndexingThreshold = config.RestoreIndexingThreshold
			}
		}
		state = loaded
		if err := validateCheckpoint(config, state); err != nil {
			return nil, importCheckpoint{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, importCheckpoint{}, fmt.Errorf("read checkpoint file: %w", err)
	}
	manager := &checkpointManager{
		path:          absolutePath,
		state:         state,
		expectedBatch: 1,
		pending:       make(map[int]batchCheckpoint),
	}
	return manager, state, nil
}

func validateCheckpoint(config importConfig, state importCheckpoint) error {
	if state.Version != checkpointVersion {
		return fmt.Errorf("checkpoint version %d is unsupported", state.Version)
	}
	if state.Dataset != datasetName || state.Source != checkpointSource(config) || state.StartPart != config.StartPart || state.PartCount != config.PartCount || state.InitialSkipRows != config.SkipRows {
		return errors.New("checkpoint does not match the selected dataset source, part range, or initial row offset")
	}
	if state.NextSkipRows < state.InitialSkipRows || state.CompletedDocuments < 0 || state.CompletedBatches < 0 {
		return errors.New("checkpoint contains invalid progress values")
	}
	if state.DeferredIndexing != config.DeferIndexing {
		return errors.New("checkpoint does not match defer-indexing mode")
	}
	if state.DeferredIndexing && (state.QdrantCollection != strings.TrimSpace(config.QdrantCollection) || state.RestoreIndexingThreshold != config.RestoreIndexingThreshold) {
		return errors.New("checkpoint does not match the Qdrant collection or restore indexing threshold")
	}
	return nil
}

func checkpointSource(config importConfig) string {
	if directory := strings.TrimSpace(config.DatasetDir); directory != "" {
		absolutePath, err := filepath.Abs(directory)
		if err == nil {
			return filepath.Clean(absolutePath)
		}
		return filepath.Clean(directory)
	}
	return strings.TrimRight(strings.TrimSpace(config.DatasetURL), "/")
}

func (manager *checkpointManager) CompleteBatch(number int, rowsRead int64, documents int) (importCheckpoint, error) {
	if manager == nil {
		return importCheckpoint{}, nil
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.pending[number] = batchCheckpoint{RowsRead: rowsRead, Documents: documents}
	advanced := false
	for {
		completed, exists := manager.pending[manager.expectedBatch]
		if !exists {
			break
		}
		delete(manager.pending, manager.expectedBatch)
		manager.state.NextSkipRows = completed.RowsRead
		manager.state.CompletedDocuments += int64(completed.Documents)
		manager.state.CompletedBatches++
		manager.expectedBatch++
		advanced = true
	}
	if advanced {
		manager.state.UpdatedAt = time.Now().UTC()
		if err := manager.writeLocked(); err != nil {
			return importCheckpoint{}, err
		}
	}
	return manager.state, nil
}

func (manager *checkpointManager) MarkDatasetComplete(rowsRead int64) error {
	if manager == nil {
		return nil
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.state.NextSkipRows = rowsRead
	manager.state.DatasetComplete = true
	manager.state.UpdatedAt = time.Now().UTC()
	return manager.writeLocked()
}

func (manager *checkpointManager) writeLocked() error {
	directory := filepath.Dir(manager.path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create checkpoint directory: %w", err)
	}
	encoded, err := json.MarshalIndent(manager.state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode checkpoint: %w", err)
	}
	encoded = append(encoded, '\n')
	temporary, err := os.CreateTemp(directory, filepath.Base(manager.path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create checkpoint temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	keep := false
	defer func() {
		_ = temporary.Close()
		if !keep {
			_ = os.Remove(temporaryPath)
		}
	}()
	if _, err := temporary.Write(encoded); err != nil {
		return fmt.Errorf("write checkpoint temporary file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync checkpoint temporary file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close checkpoint temporary file: %w", err)
	}
	if err := os.Rename(temporaryPath, manager.path); err != nil {
		return fmt.Errorf("replace checkpoint file: %w", err)
	}
	keep = true
	return nil
}
