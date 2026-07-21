package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type Duration struct {
	time.Duration
}

func (duration *Duration) UnmarshalText(text []byte) error {
	value, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	duration.Duration = value
	return nil
}

type Config struct {
	Server             ServerConfig             `toml:"server"`
	Log                LogConfig                `toml:"log"`
	Observability      ObservabilityConfig      `toml:"observability"`
	Preprocessing      PreprocessingConfig      `toml:"preprocessing"`
	Chunking           ChunkingConfig           `toml:"chunking"`
	Summary            SummaryConfig            `toml:"summary"`
	Ingestion          IngestionConfig          `toml:"ingestion"`
	TaskStore          TaskStoreConfig          `toml:"task_store"`
	Vector             VectorConfig             `toml:"vector"`
	Lexical            LexicalConfig            `toml:"lexical"`
	Embedding          EmbeddingConfig          `toml:"embedding"`
	QueryUnderstanding QueryUnderstandingConfig `toml:"query_understanding"`
	Retrieval          RetrievalConfig          `toml:"retrieval"`
	Rerank             RerankConfig             `toml:"rerank"`
	WebSearch          WebSearchConfig          `toml:"web_search"`
	WebFetch           WebFetchConfig           `toml:"web_fetch"`
	Agentic            AgenticConfig            `toml:"agentic"`
}

type ServerConfig struct {
	Listen          string   `toml:"listen"`
	ReadTimeout     Duration `toml:"read_timeout"`
	WriteTimeout    Duration `toml:"write_timeout"`
	IdleTimeout     Duration `toml:"idle_timeout"`
	ShutdownTimeout Duration `toml:"shutdown_timeout"`
	MaxBodyBytes    int64    `toml:"max_body_bytes"`
	AdminEnabled    bool     `toml:"admin_enabled"`
}

type LogConfig struct {
	Level  string `toml:"level"`
	Format string `toml:"format"`
}

type ObservabilityConfig struct {
	Enabled bool   `toml:"enabled"`
	Path    string `toml:"path"`
}

type PreprocessingConfig struct {
	MaxExtractedBytes int64    `toml:"max_extracted_bytes"`
	PDFTextCommand    []string `toml:"pdf_text_command"`
	OCRCommand        []string `toml:"ocr_command"`
	LegacyDOCCommand  []string `toml:"legacy_doc_command"`
}

type ChunkingConfig struct {
	DefaultSize       int   `toml:"default_size"`
	DefaultOverlap    int   `toml:"default_overlap"`
	DefaultParentSize int   `toml:"default_parent_size"`
	MaxExtractedBytes int64 `toml:"max_extracted_bytes"`
}

type SummaryConfig struct {
	Mode                string   `toml:"mode"`
	Provider            string   `toml:"provider"`
	BaseURL             string   `toml:"base_url"`
	APIKey              string   `toml:"api_key"`
	Model               string   `toml:"model"`
	Timeout             Duration `toml:"timeout"`
	Enabled             bool     `toml:"enabled"`
	MinDocumentChars    int      `toml:"min_document_chars"`
	MinParentCount      int      `toml:"min_parent_count"`
	MaxDocumentChars    int      `toml:"max_document_chars"`
	MaxSectionChars     int      `toml:"max_section_chars"`
	MaxSectionSummaries int      `toml:"max_section_summaries"`
	MaxLLMSummaries     int      `toml:"max_llm_summaries"`
	MaxInputChars       int      `toml:"max_input_chars"`
	RouteCandidates     int      `toml:"route_candidates"`
}

type IngestionConfig struct {
	QueueSize        int    `toml:"queue_size"`
	Workers          int    `toml:"workers"`
	TaskHistoryLimit int    `toml:"task_history_limit"`
	UploadDir        string `toml:"upload_dir"`
}

type TaskStoreConfig struct {
	Driver string `toml:"driver"`
	Path   string `toml:"path"`
}

type VectorConfig struct {
	Driver            string        `toml:"driver"`
	DefaultCollection string        `toml:"default_collection"`
	Metric            string        `toml:"metric"`
	Chromem           ChromemConfig `toml:"chromem"`
	Qdrant            QdrantConfig  `toml:"qdrant"`
	MongoDB           MongoDBConfig `toml:"mongodb"`
}

type MongoDBConfig struct {
	URI                     string   `toml:"uri"`
	Database                string   `toml:"database"`
	CollectionPrefix        string   `toml:"collection_prefix"`
	SearchIndex             string   `toml:"search_index"`
	Timeout                 Duration `toml:"timeout"`
	NumCandidatesMultiplier int      `toml:"num_candidates_multiplier"`
	AutoCreateIndex         bool     `toml:"auto_create_index"`
	FilterFields            []string `toml:"filter_fields"`
}

type ChromemConfig struct {
	Path string `toml:"path"`
}

type QdrantConfig struct {
	URL                string                         `toml:"url"`
	APIKey             string                         `toml:"api_key"`
	Timeout            Duration                       `toml:"timeout"`
	HNSWEf             int                            `toml:"hnsw_ef"`
	OnDisk             bool                           `toml:"on_disk"`
	HNSWOnDisk         bool                           `toml:"hnsw_on_disk"`
	OnDiskPayload      bool                           `toml:"on_disk_payload"`
	ScalarQuantization QdrantScalarQuantizationConfig `toml:"scalar_quantization"`
}

type QdrantScalarQuantizationConfig struct {
	Enabled             bool     `toml:"enabled"`
	Quantile            float64  `toml:"quantile"`
	AlwaysRAM           bool     `toml:"always_ram"`
	Rescore             bool     `toml:"rescore"`
	ExistingCollections []string `toml:"existing_collections"`
}

type LexicalConfig struct {
	Enabled                   bool   `toml:"enabled"`
	Path                      string `toml:"path"`
	PersisterNapUnderNumFiles int    `toml:"persister_nap_under_num_files"`
}

type EmbeddingConfig struct {
	Provider   string               `toml:"provider"`
	BaseURL    string               `toml:"base_url"`
	APIKey     string               `toml:"api_key"`
	Model      string               `toml:"model"`
	Dimensions int                  `toml:"dimensions"`
	BatchSize  int                  `toml:"batch_size"`
	Timeout    Duration             `toml:"timeout"`
	Cache      EmbeddingCacheConfig `toml:"cache"`
}

type EmbeddingCacheConfig struct {
	Enabled    bool     `toml:"enabled"`
	MaxEntries int      `toml:"max_entries"`
	TTL        Duration `toml:"ttl"`
}

type QueryUnderstandingConfig struct {
	Enabled       bool     `toml:"enabled"`
	Provider      string   `toml:"provider"`
	BaseURL       string   `toml:"base_url"`
	APIKey        string   `toml:"api_key"`
	Model         string   `toml:"model"`
	Timeout       Duration `toml:"timeout"`
	RuleFallback  bool     `toml:"rule_fallback"`
	MinConfidence float64  `toml:"min_confidence"`
	MaxSubQueries int      `toml:"max_sub_queries"`
}

type RetrievalConfig struct {
	DeferredPayload          bool                `toml:"deferred_payload"`
	ChildCandidateMultiplier int                 `toml:"child_candidate_multiplier"`
	MaxChildCandidates       int                 `toml:"max_child_candidates"`
	RoutedSearchMode         string              `toml:"routed_search_mode"`
	SoftWeighting            SoftWeightingConfig `toml:"soft_weighting"`
}

type SoftWeightingConfig struct {
	Enabled           bool     `toml:"enabled"`
	QualityWeight     float64  `toml:"quality_weight"`
	FreshnessWeight   float64  `toml:"freshness_weight"`
	FreshnessHalfLife Duration `toml:"freshness_half_life"`
	OfficialWeight    float64  `toml:"official_weight"`
	PublishedWeight   float64  `toml:"published_weight"`
	CommunityWeight   float64  `toml:"community_weight"`
	GeneratedWeight   float64  `toml:"generated_weight"`
	MinimumMultiplier float64  `toml:"minimum_multiplier"`
	MaximumMultiplier float64  `toml:"maximum_multiplier"`
}

type RerankConfig struct {
	Enabled  bool     `toml:"enabled"`
	Provider string   `toml:"provider"`
	BaseURL  string   `toml:"base_url"`
	APIKey   string   `toml:"api_key"`
	Model    string   `toml:"model"`
	TopK     int      `toml:"top_k"`
	Timeout  Duration `toml:"timeout"`
}

type WebSearchConfig struct {
	Enabled    bool     `toml:"enabled"`
	Provider   string   `toml:"provider"`
	BaseURL    string   `toml:"base_url"`
	APIKey     string   `toml:"api_key"`
	MaxResults int      `toml:"max_results"`
	Timeout    Duration `toml:"timeout"`
}

type WebFetchConfig struct {
	Enabled      bool     `toml:"enabled"`
	UserAgent    string   `toml:"user_agent"`
	Timeout      Duration `toml:"timeout"`
	MaxBodyBytes int64    `toml:"max_body_bytes"`
}

type AgenticConfig struct {
	Enabled  bool     `toml:"enabled"`
	Provider string   `toml:"provider"`
	BaseURL  string   `toml:"base_url"`
	APIKey   string   `toml:"api_key"`
	Model    string   `toml:"model"`
	MaxSteps int      `toml:"max_steps"`
	Timeout  Duration `toml:"timeout"`
}

func Default() Config {
	return Config{
		Server: ServerConfig{
			Listen:          "127.0.0.1:17890",
			ReadTimeout:     Duration{Duration: 15 * time.Second},
			WriteTimeout:    Duration{Duration: 30 * time.Second},
			IdleTimeout:     Duration{Duration: 60 * time.Second},
			ShutdownTimeout: Duration{Duration: 10 * time.Second},
			MaxBodyBytes:    8 << 20,
			AdminEnabled:    true,
		},
		Log:           LogConfig{Level: "info", Format: "text"},
		Observability: ObservabilityConfig{Enabled: true, Path: "/metrics"},
		Preprocessing: PreprocessingConfig{
			MaxExtractedBytes: 32 << 20,
		},
		Chunking: ChunkingConfig{
			DefaultSize:       800,
			DefaultOverlap:    120,
			DefaultParentSize: 2400,
		},
		Summary: SummaryConfig{
			Mode:                "extractive",
			Timeout:             Duration{Duration: 60 * time.Second},
			Enabled:             true,
			MinDocumentChars:    10000,
			MinParentCount:      8,
			MaxDocumentChars:    1600,
			MaxSectionChars:     800,
			MaxSectionSummaries: 128,
			MaxLLMSummaries:     32,
			MaxInputChars:       12000,
			RouteCandidates:     12,
		},
		Ingestion: IngestionConfig{
			QueueSize:        32,
			Workers:          1,
			TaskHistoryLimit: 500,
			UploadDir:        "./data/uploads",
		},
		TaskStore: TaskStoreConfig{
			Driver: "sqlite",
			Path:   "./data/tasks.db",
		},
		Vector: VectorConfig{
			Driver:            "chromem",
			DefaultCollection: "documents",
			Metric:            "cosine",
			Chromem:           ChromemConfig{Path: "./data/chromem"},
			Qdrant: QdrantConfig{
				URL:           "http://127.0.0.1:6333",
				Timeout:       Duration{Duration: 10 * time.Second},
				HNSWEf:        64,
				OnDisk:        true,
				HNSWOnDisk:    true,
				OnDiskPayload: true,
				ScalarQuantization: QdrantScalarQuantizationConfig{
					Quantile: 0.99,
					Rescore:  true,
				},
			},
			MongoDB: MongoDBConfig{
				URI:                     "mongodb://127.0.0.1:27017",
				Database:                "hound",
				SearchIndex:             "vector_index",
				Timeout:                 Duration{Duration: 10 * time.Second},
				NumCandidatesMultiplier: 10,
				AutoCreateIndex:         true,
			},
		},
		Lexical: LexicalConfig{
			Enabled: true,
			Path:    "./data/lexical",
		},
		Embedding: EmbeddingConfig{
			Provider:   "openai-compatible",
			BaseURL:    "http://127.0.0.1:11434/v1",
			Model:      "nomic-embed-text",
			Dimensions: 768,
			BatchSize:  32,
			Timeout:    Duration{Duration: 30 * time.Second},
			Cache: EmbeddingCacheConfig{
				Enabled: true, MaxEntries: 10000, TTL: Duration{Duration: 24 * time.Hour},
			},
		},
		QueryUnderstanding: QueryUnderstandingConfig{
			Enabled: false, Provider: "openai-compatible", Timeout: Duration{Duration: 20 * time.Second},
			RuleFallback: true, MinConfidence: 0.6, MaxSubQueries: 3,
		},
		Retrieval: RetrievalConfig{
			DeferredPayload: true, ChildCandidateMultiplier: 8, MaxChildCandidates: 1000, RoutedSearchMode: "always",
			SoftWeighting: SoftWeightingConfig{
				Enabled: true, QualityWeight: 0.12, FreshnessWeight: 0.08,
				FreshnessHalfLife: Duration{Duration: 30 * 24 * time.Hour},
				OfficialWeight:    0.12, PublishedWeight: 0.06, CommunityWeight: 0.02, GeneratedWeight: -0.05,
				MinimumMultiplier: 0.8, MaximumMultiplier: 1.3,
			},
		},
		Rerank: RerankConfig{
			Enabled:  false,
			Provider: "openai-compatible",
			TopK:     20,
			Timeout:  Duration{Duration: 30 * time.Second},
		},
		WebSearch: WebSearchConfig{
			Enabled:    false,
			MaxResults: 10,
			Timeout:    Duration{Duration: 20 * time.Second},
		},
		WebFetch: WebFetchConfig{
			Enabled:      false,
			UserAgent:    "hound/0.1",
			Timeout:      Duration{Duration: 30 * time.Second},
			MaxBodyBytes: 4 << 20,
		},
		Agentic: AgenticConfig{
			Enabled:  false,
			Provider: "openai-compatible",
			MaxSteps: 5,
			Timeout:  Duration{Duration: 2 * time.Minute},
		},
	}
}

func Load(path string) (Config, error) {
	value := Default()
	metadata, err := toml.DecodeFile(path, &value)
	if err != nil {
		return Config{}, fmt.Errorf("decode config %q: %w", path, err)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return Config{}, fmt.Errorf("unknown config fields: %s", strings.Join(keys, ", "))
	}
	if err := value.Validate(); err != nil {
		return Config{}, err
	}
	return value, nil
}
