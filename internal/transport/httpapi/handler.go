package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type handler struct {
	api          application.API
	readiness    ReadinessCheck
	logger       *slog.Logger
	maxBodyBytes int64
	uploadStore  ports.UploadStore
}

func (handler *handler) registerRoutes(router gin.IRouter) {
	router.GET("/healthz", handler.health)
	router.GET("/readyz", handler.ready)

	api := router.Group("/api/v1")
	api.POST("/documents", handler.ingestDocuments)
	api.POST("/documents/upload", handler.uploadDocuments)
	api.GET("/tasks", handler.listIngestionTasks)
	api.POST("/query/understand", handler.understandQuery)
	api.POST("/search", handler.search)
	api.POST("/search/hybrid", handler.hybridSearch)
	api.POST("/embeddings", handler.embed)
	api.POST("/rerank", handler.rerank)
	api.POST("/web/search", handler.webSearch)
	api.POST("/web/fetch", handler.webFetch)
	api.POST("/agentic/search", handler.agenticSearch)
	api.POST("/agentic/fetch", handler.agenticFetch)
	api.GET("/collections", handler.listCollections)
	api.GET("/admin/database", handler.databaseStatus)
	api.GET("/admin/database/records", handler.listDatabaseRecords)
	api.DELETE("/admin/database/records", handler.deleteDatabaseRecord)
	api.DELETE("/admin/database/documents", handler.deleteDatabaseDocument)
}

func (handler *handler) listCollections(contextValue *gin.Context) {
	if _, ok := handler.databaseQuery(contextValue); !ok {
		return
	}
	result, err := handler.api.ListCollections(contextValue.Request.Context())
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) understandQuery(contextValue *gin.Context) {
	var input application.QueryUnderstandingRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.UnderstandQuery(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) databaseStatus(contextValue *gin.Context) {
	query, ok := handler.databaseQuery(contextValue, "collection")
	if !ok {
		return
	}
	result, err := handler.api.DatabaseStatus(contextValue.Request.Context(), application.DatabaseStatusRequest{
		Collection: query.Get("collection"),
	})
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) health(contextValue *gin.Context) {
	contextValue.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (handler *handler) ready(contextValue *gin.Context) {
	if handler.readiness != nil {
		if err := handler.readiness(contextValue.Request.Context()); err != nil {
			handler.logger.Warn("readiness check failed", "error", err)
			writeError(contextValue, http.StatusServiceUnavailable, "not_ready", "dependency check failed")
			return
		}
	}
	contextValue.JSON(http.StatusOK, gin.H{"status": "ready"})
}

func (handler *handler) ingestDocuments(contextValue *gin.Context) {
	var input application.IngestDocumentsRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.IngestDocuments(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusAccepted, result)
}

func (handler *handler) search(contextValue *gin.Context) {
	var input application.SearchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.Search(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) hybridSearch(contextValue *gin.Context) {
	var input application.HybridSearchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.HybridSearch(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) embed(contextValue *gin.Context) {
	var input application.EmbeddingRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.Embed(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) rerank(contextValue *gin.Context) {
	var input application.RerankRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.Rerank(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) webSearch(contextValue *gin.Context) {
	var input application.WebSearchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.WebSearch(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) webFetch(contextValue *gin.Context) {
	var input application.WebFetchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.WebFetch(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) agenticSearch(contextValue *gin.Context) {
	var input application.AgenticSearchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.AgenticSearch(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) agenticFetch(contextValue *gin.Context) {
	var input application.AgenticFetchRequest
	if err := bindJSON(contextValue, handler.maxBodyBytes, &input); err != nil {
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.AgenticFetch(contextValue.Request.Context(), input)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) writeDecodeError(contextValue *gin.Context, err error) {
	writeError(contextValue, http.StatusBadRequest, "invalid_request", err.Error())
}

func (handler *handler) writeApplicationError(contextValue *gin.Context, err error) {
	if errors.Is(err, domain.ErrInvalidArgument) {
		writeError(contextValue, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if errors.Is(err, domain.ErrNotImplemented) {
		writeError(contextValue, http.StatusNotImplemented, "not_implemented", err.Error())
		return
	}
	if errors.Is(err, domain.ErrQueueFull) {
		writeError(contextValue, http.StatusTooManyRequests, "queue_full", err.Error())
		return
	}
	if errors.Is(err, domain.ErrUnavailable) {
		writeError(contextValue, http.StatusServiceUnavailable, "capability_unavailable", err.Error())
		return
	}
	handler.logger.Error("request failed", "method", contextValue.Request.Method, "path", contextValue.Request.URL.Path, "error", err)
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(contextValue, http.StatusGatewayTimeout, "upstream_timeout", "upstream service timed out")
		return
	}
	if errors.Is(err, domain.ErrUpstream) {
		writeError(contextValue, http.StatusBadGateway, "upstream_error", "upstream service error")
		return
	}
	writeError(contextValue, http.StatusInternalServerError, "internal_error", "internal server error")
}
