package bootstrap

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/config"
	"github.com/dengzii/hound/internal/observability"
	"github.com/dengzii/hound/internal/ports"
	"github.com/dengzii/hound/internal/transport/httpapi"
	"github.com/dengzii/hound/internal/webui"
)

type Runtime struct {
	server          *httpapi.Server
	service         *application.Service
	vectorStore     ports.VectorStore
	shutdownTimeout time.Duration
	logger          *slog.Logger
}

func New(configValue config.Config, logger *slog.Logger) (*Runtime, error) {
	comps, err := buildComponents(configValue)
	if err != nil {
		return nil, err
	}

	var metrics *observability.Registry
	if configValue.Observability.Enabled {
		metrics = observability.NewRegistry()
	}
	service := application.NewService(application.Dependencies{
		Options: application.Options{
			VectorDriver:        configValue.Vector.Driver,
			DefaultCollection:   configValue.Vector.DefaultCollection,
			VectorMetric:        configValue.Vector.Metric,
			EmbeddingDimensions: configValue.Embedding.Dimensions,
			DefaultRerankTopK:   configValue.Rerank.TopK,
			DefaultWebResults:   configValue.WebSearch.MaxResults,
			AgenticMaxSteps:     configValue.Agentic.MaxSteps,
			IngestionQueueSize:  configValue.Ingestion.QueueSize,
			IngestionWorkers:    configValue.Ingestion.Workers,
			IngestionTaskLimit:  configValue.Ingestion.TaskHistoryLimit,
			EmbeddingCache: application.EmbeddingCacheOptions{
				Enabled:    configValue.Embedding.Cache.Enabled,
				MaxEntries: configValue.Embedding.Cache.MaxEntries,
				TTL:        configValue.Embedding.Cache.TTL.Duration,
			},
			QueryUnderstanding: application.QueryUnderstandingServiceOptions{
				Enabled:       configValue.QueryUnderstanding.Enabled,
				RuleFallback:  configValue.QueryUnderstanding.RuleFallback,
				MinConfidence: configValue.QueryUnderstanding.MinConfidence,
				MaxSubQueries: configValue.QueryUnderstanding.MaxSubQueries,
			},
			Retrieval: application.RetrievalOptions{
				DeferredPayload:          configValue.Retrieval.DeferredPayload,
				ChildCandidateMultiplier: configValue.Retrieval.ChildCandidateMultiplier,
				MaxChildCandidates:       configValue.Retrieval.MaxChildCandidates,
				RoutedSearchMode:         application.RoutedSearchMode(configValue.Retrieval.RoutedSearchMode),
			},
			SoftWeighting: application.SoftWeightingOptions{
				Enabled:           configValue.Retrieval.SoftWeighting.Enabled,
				QualityWeight:     configValue.Retrieval.SoftWeighting.QualityWeight,
				FreshnessWeight:   configValue.Retrieval.SoftWeighting.FreshnessWeight,
				FreshnessHalfLife: configValue.Retrieval.SoftWeighting.FreshnessHalfLife.Duration,
				AuthorityWeights: map[string]float64{
					"official":  configValue.Retrieval.SoftWeighting.OfficialWeight,
					"published": configValue.Retrieval.SoftWeighting.PublishedWeight,
					"community": configValue.Retrieval.SoftWeighting.CommunityWeight,
					"generated": configValue.Retrieval.SoftWeighting.GeneratedWeight,
				},
				MinimumMultiplier: configValue.Retrieval.SoftWeighting.MinimumMultiplier,
				MaximumMultiplier: configValue.Retrieval.SoftWeighting.MaximumMultiplier,
			},
			Summary: application.SummaryOptions{
				Mode:                configValue.Summary.Mode,
				Enabled:             configValue.Summary.Enabled,
				MinDocumentChars:    configValue.Summary.MinDocumentChars,
				MinParentCount:      configValue.Summary.MinParentCount,
				MaxDocumentChars:    configValue.Summary.MaxDocumentChars,
				MaxSectionChars:     configValue.Summary.MaxSectionChars,
				MaxSectionSummaries: configValue.Summary.MaxSectionSummaries,
				MaxLLMSummaries:     configValue.Summary.MaxLLMSummaries,
				MaxInputChars:       configValue.Summary.MaxInputChars,
				RouteCandidates:     configValue.Summary.RouteCandidates,
			},
		},
		Preprocessor:      comps.preprocessor,
		Chunker:           comps.chunker,
		UploadStore:       comps.uploadStore,
		Embedder:          comps.embedder,
		Reranker:          comps.reranker,
		VectorStore:       comps.vectorStore,
		LexicalIndex:      comps.lexicalIndex,
		TaskStore:         comps.taskStore,
		WebSearcher:       comps.webSearcher,
		WebFetcher:        comps.webFetcher,
		AgentModel:        comps.agentModel,
		QueryUnderstander: comps.queryUnderstander,
		Summarizer:        comps.summarizer,
		Metrics:           metrics,
	})
	if _, err := service.RecoverIngestionTasks(context.Background()); err != nil {
		_ = service.Close(context.Background())
		_ = comps.vectorStore.Close()
		return nil, err
	}

	var adminFS fs.FS
	if configValue.Server.AdminEnabled {
		adminFS, err = webui.FS()
		if err != nil {
			_ = service.Close(context.Background())
			_ = comps.vectorStore.Close()
			return nil, err
		}
	}

	server, err := httpapi.New(httpapi.Options{
		Listen:       configValue.Server.Listen,
		ReadTimeout:  configValue.Server.ReadTimeout.Duration,
		WriteTimeout: configValue.Server.WriteTimeout.Duration,
		IdleTimeout:  configValue.Server.IdleTimeout.Duration,
		MaxBodyBytes: configValue.Server.MaxBodyBytes,
		AdminEnabled: configValue.Server.AdminEnabled,
		AdminFS:      adminFS,
		API:          service,
		UploadStore:  comps.uploadStore,
		Readiness:    comps.vectorStore.Ping,
		Logger:       logger,
		Metrics:      metrics,
		MetricsPath:  configValue.Observability.Path,
	})
	if err != nil {
		_ = service.Close(context.Background())
		_ = comps.vectorStore.Close()
		return nil, err
	}

	return &Runtime{
		server:          server,
		service:         service,
		vectorStore:     comps.vectorStore,
		shutdownTimeout: configValue.Server.ShutdownTimeout.Duration,
		logger:          logger,
	}, nil
}

func (runtime *Runtime) Addr() string {
	return runtime.server.Addr()
}

func (runtime *Runtime) Run(ctx context.Context) error {
	serverErrors := make(chan error, 1)
	go func() {
		err := runtime.server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErrors <- err
	}()

	select {
	case err := <-serverErrors:
		shutdownContext, cancel := context.WithTimeout(context.Background(), runtime.shutdownTimeout)
		defer cancel()
		return errors.Join(err, runtime.service.Close(shutdownContext), runtime.vectorStore.Close())
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), runtime.shutdownTimeout)
		defer cancel()
		runtime.logger.Info("shutting down HTTP server")
		return errors.Join(runtime.server.Shutdown(shutdownContext), runtime.service.Close(shutdownContext), runtime.vectorStore.Close())
	}
}
