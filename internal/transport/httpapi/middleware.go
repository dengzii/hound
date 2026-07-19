package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dengzii/hound/internal/observability"
)

func logRequests(logger *slog.Logger, metrics *observability.Registry) gin.HandlerFunc {
	return func(contextValue *gin.Context) {
		startedAt := time.Now()
		contextValue.Next()
		path := contextValue.FullPath()
		if path == "" {
			path = contextValue.Request.URL.Path
		}
		metrics.RecordHTTP(contextValue.Request.Method, path, contextValue.Writer.Status(), time.Since(startedAt))
		logger.Info(
			"HTTP request",
			"method", contextValue.Request.Method,
			"path", contextValue.Request.URL.Path,
			"status", contextValue.Writer.Status(),
			"duration", time.Since(startedAt),
		)
	}
}

func recoverPanic(logger *slog.Logger) gin.HandlerFunc {
	return func(contextValue *gin.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("HTTP handler panic", "method", contextValue.Request.Method, "path", contextValue.Request.URL.Path, "panic", recovered)
				if !contextValue.Writer.Written() {
					writeError(contextValue, http.StatusInternalServerError, "internal_error", "internal server error")
					return
				}
				contextValue.Abort()
			}
		}()
		contextValue.Next()
	}
}
