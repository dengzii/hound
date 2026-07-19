package httpapi

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
)

type errorResponse struct {
	Error apiError `json:"error"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func bindJSON(contextValue *gin.Context, maxBytes int64, destination any) error {
	contextValue.Request.Body = http.MaxBytesReader(contextValue.Writer, contextValue.Request.Body, maxBytes)
	if err := contextValue.ShouldBindJSON(destination); err != nil {
		return fmt.Errorf("decode JSON body: %w", err)
	}
	return nil
}

func writeError(contextValue *gin.Context, status int, code, message string) {
	contextValue.AbortWithStatusJSON(status, errorResponse{Error: apiError{Code: code, Message: message}})
}
