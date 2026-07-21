package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultIngestionAndSummaryConfigIsValid(t *testing.T) {
	config := Default()
	if config.Server.Listen != "127.0.0.1:17890" {
		t.Fatalf("unexpected default server listen address: %q", config.Server.Listen)
	}
	if config.Preprocessing.MaxExtractedBytes != 32<<20 {
		t.Fatalf("unexpected default extraction limit: %d", config.Preprocessing.MaxExtractedBytes)
	}
	if config.Ingestion.UploadDir != "./data/uploads" {
		t.Fatalf("unexpected default upload directory: %q", config.Ingestion.UploadDir)
	}
	if config.TaskStore.Driver != "sqlite" || config.TaskStore.Path != "./data/tasks.db" {
		t.Fatalf("unexpected default task store config: %#v", config.TaskStore)
	}
	if !config.Summary.Enabled || config.Summary.RouteCandidates != 12 || config.Summary.MinDocumentChars != 10000 {
		t.Fatalf("unexpected default summary config: %#v", config.Summary)
	}
	if !config.Lexical.Enabled || config.Lexical.Path != "./data/lexical" || config.Lexical.PersisterNapUnderNumFiles != 0 {
		t.Fatalf("unexpected default lexical config: %#v", config.Lexical)
	}
	quantization := config.Vector.Qdrant.ScalarQuantization
	if config.Vector.Qdrant.HNSWEf != 64 || !config.Vector.Qdrant.OnDisk || !config.Vector.Qdrant.HNSWOnDisk || !config.Vector.Qdrant.OnDiskPayload ||
		quantization.Enabled || quantization.Quantile != 0.99 || quantization.AlwaysRAM || !quantization.Rescore {
		t.Fatalf("unexpected default qdrant storage config: %#v", config.Vector.Qdrant)
	}
	if !config.Observability.Enabled || config.Observability.Path != "/metrics" {
		t.Fatalf("unexpected default observability config: %#v", config.Observability)
	}
	if !config.Embedding.Cache.Enabled || config.Embedding.Cache.MaxEntries != 10000 {
		t.Fatalf("unexpected default embedding cache: %#v", config.Embedding.Cache)
	}
	if !config.Retrieval.DeferredPayload || config.Retrieval.ChildCandidateMultiplier != 8 || config.Retrieval.MaxChildCandidates != 1000 || config.Retrieval.RoutedSearchMode != "always" {
		t.Fatalf("unexpected default retrieval tuning: %#v", config.Retrieval)
	}
	if !config.Retrieval.SoftWeighting.Enabled || config.Retrieval.SoftWeighting.MaximumMultiplier != 1.3 {
		t.Fatalf("unexpected default soft weighting: %#v", config.Retrieval.SoftWeighting)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("validate default config: %v", err)
	}
}

func TestValidateAcceptsMongoDBVectorStore(t *testing.T) {
	config := Default()
	config.Vector.Driver = "mongodb"
	if err := config.Validate(); err != nil {
		t.Fatalf("validate mongodb config: %v", err)
	}
	config.Vector.MongoDB.Database = ""
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "vector.mongodb") {
		t.Fatalf("unexpected mongodb validation error: %v", err)
	}
}

func TestLoadAndValidateQdrantHNSWEf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.toml")
	if err := os.WriteFile(path, []byte("[vector]\ndriver = \"qdrant\"\n[vector.qdrant]\nhnsw_ef = 384\n[vector.qdrant.scalar_quantization]\nenabled = true\nquantile = 0.98\nalways_ram = true\nrescore = false\nexisting_collections = [\"wikipedia\"]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("load qdrant config: %v", err)
	}
	if config.Vector.Qdrant.HNSWEf != 384 {
		t.Fatalf("unexpected qdrant hnsw_ef: %d", config.Vector.Qdrant.HNSWEf)
	}
	quantization := config.Vector.Qdrant.ScalarQuantization
	if !quantization.Enabled || quantization.Quantile != 0.98 || !quantization.AlwaysRAM || quantization.Rescore || len(quantization.ExistingCollections) != 1 || quantization.ExistingCollections[0] != "wikipedia" {
		t.Fatalf("unexpected qdrant scalar quantization config: %#v", quantization)
	}

	config.Vector.Qdrant.HNSWEf = -1
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "vector.qdrant.hnsw_ef") {
		t.Fatalf("unexpected negative hnsw_ef validation error: %v", err)
	}

	config = Default()
	config.Vector.Driver = "qdrant"
	config.Vector.Qdrant.ScalarQuantization.Enabled = true
	config.Vector.Qdrant.ScalarQuantization.Quantile = 0.49
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "scalar_quantization.quantile") {
		t.Fatalf("unexpected scalar quantization validation error: %v", err)
	}

	config = Default()
	config.Vector.Driver = "qdrant"
	config.Vector.Qdrant.ScalarQuantization.ExistingCollections = []string{"wikipedia", "wikipedia"}
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("unexpected duplicate quantization collection error: %v", err)
	}
}

func TestLoadAndValidateRetrievalTuning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.toml")
	if err := os.WriteFile(path, []byte("[retrieval]\ndeferred_payload = false\nchild_candidate_multiplier = 3\nmax_child_candidates = 250\nrouted_search_mode = \"adaptive\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("load retrieval config: %v", err)
	}
	if config.Retrieval.DeferredPayload || config.Retrieval.ChildCandidateMultiplier != 3 || config.Retrieval.MaxChildCandidates != 250 || config.Retrieval.RoutedSearchMode != "adaptive" {
		t.Fatalf("unexpected retrieval config: %#v", config.Retrieval)
	}
}
func TestValidateRejectsInvalidOptionalRetrievalFeatures(t *testing.T) {
	config := Default()
	config.Embedding.Cache.TTL.Duration = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "embedding.cache") {
		t.Fatalf("unexpected cache validation error: %v", err)
	}

	config = Default()
	config.QueryUnderstanding.Enabled = true
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "query_understanding") {
		t.Fatalf("unexpected query understanding validation error: %v", err)
	}

	config = Default()
	config.Retrieval.ChildCandidateMultiplier = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "child_candidate_multiplier") {
		t.Fatalf("unexpected child candidate validation error: %v", err)
	}

	config = Default()
	config.Retrieval.MaxChildCandidates = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "max_child_candidates") {
		t.Fatalf("unexpected max child candidates validation error: %v", err)
	}

	config = Default()
	config.Retrieval.RoutedSearchMode = "sometimes"
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "routed_search_mode") {
		t.Fatalf("unexpected routed search mode validation error: %v", err)
	}

	config = Default()
	config.Retrieval.SoftWeighting.MaximumMultiplier = 0.5
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "soft_weighting") {
		t.Fatalf("unexpected soft weighting validation error: %v", err)
	}
}

func TestValidateRejectsMissingUploadDirectory(t *testing.T) {
	config := Default()
	config.Ingestion.UploadDir = ""
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "ingestion.upload_dir") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestValidateRejectsUnsupportedTaskStore(t *testing.T) {
	config := Default()
	config.TaskStore.Driver = "memory"
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "task_store.driver") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestValidateRejectsMissingPreprocessingExtractionLimit(t *testing.T) {
	config := Default()
	config.Preprocessing.MaxExtractedBytes = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "preprocessing.max_extracted_bytes") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestValidatePreprocessingCommands(t *testing.T) {
	config := Default()
	config.Preprocessing.OCRCommand = []string{"ocr-tool", "{input}"}
	if err := config.Validate(); err != nil {
		t.Fatalf("validate OCR command: %v", err)
	}

	config.Preprocessing.OCRCommand = []string{"ocr-tool", "--stdout"}
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "{input}") {
		t.Fatalf("unexpected missing input placeholder error: %v", err)
	}

	config = Default()
	config.Preprocessing.LegacyDOCCommand = []string{"converter", "", "{input}"}
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "empty token") {
		t.Fatalf("unexpected empty command token error: %v", err)
	}
}

func TestValidateRejectsInvalidSummaryConfig(t *testing.T) {
	config := Default()
	config.Summary.RouteCandidates = 0
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "summary.route_candidates") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestValidateSummaryLLMProvider(t *testing.T) {
	config := Default()
	config.Summary.Mode = "llm"
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "summary requires") {
		t.Fatalf("expected missing summary provider validation error: %v", err)
	}
	config.Summary.Provider = "openai-compatible"
	config.Summary.BaseURL = "http://127.0.0.1:11434/v1"
	config.Summary.Model = "summary-model"
	if err := config.Validate(); err != nil {
		t.Fatalf("validate configured summary provider: %v", err)
	}
}

func TestValidateRejectsMissingLexicalPath(t *testing.T) {
	config := Default()
	config.Lexical.Path = ""
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "lexical.path") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestLoadAndValidateLexicalPersisterThreshold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.toml")
	if err := os.WriteFile(path, []byte("[lexical]\npersister_nap_under_num_files = 100000\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("load lexical config: %v", err)
	}
	if config.Lexical.PersisterNapUnderNumFiles != 100000 {
		t.Fatalf("unexpected lexical persister threshold: %d", config.Lexical.PersisterNapUnderNumFiles)
	}
	config.Lexical.PersisterNapUnderNumFiles = -1
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "lexical.persister_nap_under_num_files") {
		t.Fatalf("unexpected lexical threshold validation error: %v", err)
	}
}

func TestLoadPreservesDefaultExtractionLimitWhenFieldIsOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.toml")
	if err := os.WriteFile(path, []byte("[chunking]\ndefault_size = 400\ndefault_overlap = 40\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if config.Preprocessing.MaxExtractedBytes != 32<<20 {
		t.Fatalf("unexpected inherited extraction limit: %d", config.Preprocessing.MaxExtractedBytes)
	}
	if config.Ingestion.UploadDir != "./data/uploads" {
		t.Fatalf("unexpected inherited upload directory: %q", config.Ingestion.UploadDir)
	}
	if !config.Summary.Enabled || config.Summary.RouteCandidates != 12 {
		t.Fatalf("unexpected inherited summary config: %#v", config.Summary)
	}
	if !config.Lexical.Enabled || config.Lexical.Path != "./data/lexical" {
		t.Fatalf("unexpected inherited lexical config: %#v", config.Lexical)
	}
	if !config.Vector.Qdrant.OnDisk || !config.Vector.Qdrant.HNSWOnDisk || !config.Vector.Qdrant.OnDiskPayload {
		t.Fatalf("unexpected inherited qdrant storage config: %#v", config.Vector.Qdrant)
	}
}

func TestLoadAcceptsLegacyChunkingExtractionLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.toml")
	if err := os.WriteFile(path, []byte("[chunking]\nmax_extracted_bytes = 4096\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if config.Chunking.MaxExtractedBytes != 4096 || config.Preprocessing.MaxExtractedBytes != 32<<20 {
		t.Fatalf("unexpected compatibility config: preprocessing=%d chunking=%d", config.Preprocessing.MaxExtractedBytes, config.Chunking.MaxExtractedBytes)
	}
}

func TestRepositoryConfigExamplesLoad(t *testing.T) {
	for _, path := range []string{
		filepath.Join("..", "..", "config", "hound.example.toml"),
		filepath.Join("..", "..", "deploy", "hound.example.toml"),
		filepath.Join("..", "..", "deploy", "hound.server.toml"),
	} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if _, err := Load(path); err != nil {
				t.Fatalf("load repository config example %q: %v", path, err)
			}
		})
	}
}
