package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQdrantBulkManagerPreparesIdempotentlyAndRestores(t *testing.T) {
	indexingThreshold := 10000
	payloadIndexed := false
	indexRequests := 0
	thresholdUpdates := make([]int, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/collections/wikipedia":
			payloadSchema := map[string]any{}
			if payloadIndexed {
				payloadSchema[qdrantDocumentIDPayloadField] = map[string]any{"data_type": "keyword"}
			}
			_ = json.NewEncoder(response).Encode(map[string]any{
				"result": map[string]any{
					"payload_schema": payloadSchema,
					"config": map[string]any{
						"optimizer_config": map[string]any{"indexing_threshold": indexingThreshold},
					},
				},
				"status": "ok",
			})
		case request.Method == http.MethodPut && request.URL.Path == "/collections/wikipedia/index":
			if request.URL.Query().Get("wait") != "true" {
				t.Error("payload index creation must wait for completion")
			}
			var body struct {
				FieldName   string `json:"field_name"`
				FieldSchema string `json:"field_schema"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatalf("decode payload index request: %v", err)
			}
			if body.FieldName != qdrantDocumentIDPayloadField || body.FieldSchema != "keyword" {
				t.Errorf("unexpected payload index request %#v", body)
			}
			payloadIndexed = true
			indexRequests++
			_ = json.NewEncoder(response).Encode(map[string]any{"result": true, "status": "ok"})
		case request.Method == http.MethodPatch && request.URL.Path == "/collections/wikipedia":
			var body struct {
				OptimizersConfig struct {
					IndexingThreshold int `json:"indexing_threshold"`
				} `json:"optimizers_config"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatalf("decode optimizer request: %v", err)
			}
			indexingThreshold = body.OptimizersConfig.IndexingThreshold
			thresholdUpdates = append(thresholdUpdates, indexingThreshold)
			_ = json.NewEncoder(response).Encode(map[string]any{"result": true, "status": "ok"})
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()

	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.DeferIndexing = true
	config.QdrantURL = server.URL
	config.QdrantCollection = "wikipedia"
	config.RestoreIndexingThreshold = 10000
	config.CheckpointFile = filepath.Join(t.TempDir(), "checkpoint.json")
	manager, err := newQdrantBulkManager(config, server.Client())
	if err != nil {
		t.Fatalf("create bulk manager: %v", err)
	}
	if err := manager.Prepare(context.Background()); err != nil {
		t.Fatalf("prepare bulk import: %v", err)
	}
	if err := manager.Prepare(context.Background()); err != nil {
		t.Fatalf("prepare bulk import again: %v", err)
	}
	if err := manager.Restore(context.Background()); err != nil {
		t.Fatalf("restore indexing: %v", err)
	}
	if indexRequests != 1 {
		t.Fatalf("unexpected payload index request count %d", indexRequests)
	}
	if len(thresholdUpdates) != 2 || thresholdUpdates[0] != 0 || thresholdUpdates[1] != 10000 {
		t.Fatalf("unexpected indexing threshold updates %v", thresholdUpdates)
	}
}

func TestDeferredIndexingValidation(t *testing.T) {
	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.DeferIndexing = true
	config.QdrantURL = "http://127.0.0.1:6333"
	config.QdrantCollection = "wikipedia"
	config.RestoreIndexingThreshold = 10000
	config.WaitForTasks = true
	if err := config.Validate(); err == nil {
		t.Fatal("expected missing checkpoint error")
	}
	config.CheckpointFile = filepath.Join(t.TempDir(), "checkpoint.json")
	if err := config.Validate(); err != nil {
		t.Fatalf("validate deferred indexing config: %v", err)
	}
	config.DryRun = true
	if err := config.Validate(); err == nil {
		t.Fatal("expected dry-run deferred indexing error")
	}
}

func TestCheckpointVersionOneMigratesDeferredIndexingSettings(t *testing.T) {
	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.DeferIndexing = true
	config.QdrantURL = "http://127.0.0.1:6333"
	config.QdrantCollection = "wikipedia"
	config.RestoreIndexingThreshold = 10000
	config.CheckpointFile = filepath.Join(t.TempDir(), "checkpoint.json")
	legacy := importCheckpoint{
		Version:            1,
		Dataset:            datasetName,
		Source:             checkpointSource(config),
		PartCount:          config.PartCount,
		NextSkipRows:       5490,
		CompletedDocuments: 5490,
		CompletedBatches:   549,
		UpdatedAt:          time.Now().UTC(),
	}
	encoded, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatalf("encode legacy checkpoint: %v", err)
	}
	if err := os.WriteFile(config.CheckpointFile, append(encoded, '\n'), 0o644); err != nil {
		t.Fatalf("write legacy checkpoint: %v", err)
	}
	_, state, err := openCheckpoint(config)
	if err != nil {
		t.Fatalf("open migrated checkpoint: %v", err)
	}
	if state.Version != checkpointVersion || !state.DeferredIndexing || state.QdrantCollection != "wikipedia" || state.RestoreIndexingThreshold != 10000 {
		t.Fatalf("unexpected migrated checkpoint %#v", state)
	}
}

func TestCheckpointVersionTwoRejectsDeferredIndexingModeChange(t *testing.T) {
	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.DeferIndexing = true
	config.QdrantCollection = "wikipedia"
	config.RestoreIndexingThreshold = 10000
	state := importCheckpoint{
		Version:   checkpointVersion,
		Dataset:   datasetName,
		Source:    checkpointSource(config),
		PartCount: config.PartCount,
	}
	if err := validateCheckpoint(config, state); err == nil {
		t.Fatal("expected deferred indexing mode mismatch")
	}
}

func TestCompletedCheckpointRestoresDeferredIndexing(t *testing.T) {
	indexingThreshold := 0
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPatch || request.URL.Path != "/collections/wikipedia" {
			http.NotFound(response, request)
			return
		}
		var body struct {
			OptimizersConfig struct {
				IndexingThreshold int `json:"indexing_threshold"`
			} `json:"optimizers_config"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatalf("decode optimizer request: %v", err)
		}
		indexingThreshold = body.OptimizersConfig.IndexingThreshold
		_ = json.NewEncoder(response).Encode(map[string]any{"result": true, "status": "ok"})
	}))
	defer server.Close()

	config := testImportConfig("https://example.test/wikipedia", "http://example.test")
	config.DeferIndexing = true
	config.QdrantURL = server.URL
	config.QdrantCollection = "wikipedia"
	config.RestoreIndexingThreshold = 10000
	config.CheckpointFile = filepath.Join(t.TempDir(), "checkpoint.json")
	state := importCheckpoint{
		Version:                  checkpointVersion,
		Dataset:                  datasetName,
		Source:                   checkpointSource(config),
		PartCount:                config.PartCount,
		DatasetComplete:          true,
		DeferredIndexing:         true,
		QdrantCollection:         "wikipedia",
		RestoreIndexingThreshold: 10000,
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("encode checkpoint: %v", err)
	}
	if err := os.WriteFile(config.CheckpointFile, encoded, 0o644); err != nil {
		t.Fatalf("write checkpoint: %v", err)
	}
	var output bytes.Buffer
	if err := newImporter(config, &output).Run(context.Background()); err != nil {
		t.Fatalf("restore completed checkpoint: %v", err)
	}
	if indexingThreshold != 10000 {
		t.Fatalf("unexpected restored indexing threshold %d", indexingThreshold)
	}
	if !bytes.Contains(output.Bytes(), []byte("checkpoint_complete=true")) {
		t.Fatalf("unexpected output %s", output.String())
	}
}
