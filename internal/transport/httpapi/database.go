package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/dengzii/hound/internal/application"
)

func (handler *handler) listDatabaseRecords(contextValue *gin.Context) {
	query, ok := handler.databaseQuery(contextValue, "collection", "limit", "cursor", "kind", "document_id")
	if !ok {
		return
	}
	request := application.ListDatabaseRecordsRequest{
		Collection: query.Get("collection"),
		Cursor:     query.Get("cursor"),
		RecordKind: query.Get("kind"),
		DocumentID: query.Get("document_id"),
	}
	if value := strings.TrimSpace(query.Get("limit")); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil {
			handler.writeDecodeError(contextValue, fmt.Errorf("limit must be an integer: %w", err))
			return
		}
		request.Limit = limit
	}
	result, err := handler.api.ListDatabaseRecords(contextValue.Request.Context(), request)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) deleteDatabaseRecord(contextValue *gin.Context) {
	query, ok := handler.databaseQuery(contextValue, "collection", "id")
	if !ok {
		return
	}
	err := handler.api.DeleteDatabaseRecord(contextValue.Request.Context(), application.DeleteDatabaseRecordRequest{
		Collection: query.Get("collection"),
		ID:         query.Get("id"),
	})
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.Status(http.StatusNoContent)
}

func (handler *handler) deleteDatabaseDocument(contextValue *gin.Context) {
	query, ok := handler.databaseQuery(contextValue, "collection", "document_id")
	if !ok {
		return
	}
	err := handler.api.DeleteDatabaseDocument(contextValue.Request.Context(), application.DeleteDatabaseDocumentRequest{
		Collection: query.Get("collection"),
		DocumentID: query.Get("document_id"),
	})
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.Status(http.StatusNoContent)
}

func (handler *handler) databaseQuery(contextValue *gin.Context, allowedKeys ...string) (url.Values, bool) {
	allowed := make(map[string]struct{}, len(allowedKeys))
	for _, key := range allowedKeys {
		allowed[key] = struct{}{}
	}
	query := contextValue.Request.URL.Query()
	for key, values := range query {
		if _, exists := allowed[key]; !exists {
			handler.writeDecodeError(contextValue, fmt.Errorf("unknown query parameter %q", key))
			return nil, false
		}
		if len(values) != 1 {
			handler.writeDecodeError(contextValue, fmt.Errorf("query parameter %q must be provided once", key))
			return nil, false
		}
	}
	return query, true
}
