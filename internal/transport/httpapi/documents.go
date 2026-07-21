package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const (
	maxUploadFiles          = 100
	maxUploadFormFieldBytes = 1 << 20
)

func (handler *handler) uploadDocuments(contextValue *gin.Context) {
	if handler.uploadStore == nil {
		handler.writeApplicationError(contextValue, fmt.Errorf("%w: upload storage", domain.ErrUnavailable))
		return
	}
	input, err := handler.decodeDocumentUpload(contextValue)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeError(contextValue, http.StatusRequestEntityTooLarge, "request_too_large", err.Error())
			return
		}
		handler.writeDecodeError(contextValue, err)
		return
	}
	result, err := handler.api.IngestUploadedDocuments(contextValue.Request.Context(), input)
	if err != nil {
		err = errors.Join(err, handler.deleteStoredUploads(input.Files))
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusAccepted, result)
}

func (handler *handler) listIngestionTasks(contextValue *gin.Context) {
	query := contextValue.Request.URL.Query()
	for key := range query {
		if key != "status" && key != "limit" {
			handler.writeDecodeError(contextValue, fmt.Errorf("unknown query parameter %q", key))
			return
		}
		if len(query[key]) != 1 {
			handler.writeDecodeError(contextValue, fmt.Errorf("query parameter %q must be provided once", key))
			return
		}
	}
	request := application.ListIngestionTasksRequest{
		Status: domain.IngestionTaskStatus(strings.TrimSpace(query.Get("status"))),
	}
	if value := strings.TrimSpace(query.Get("limit")); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil {
			handler.writeDecodeError(contextValue, fmt.Errorf("limit must be an integer: %w", err))
			return
		}
		request.Limit = limit
	}
	result, err := handler.api.ListIngestionTasks(contextValue.Request.Context(), request)
	if err != nil {
		handler.writeApplicationError(contextValue, err)
		return
	}
	contextValue.JSON(http.StatusOK, result)
}

func (handler *handler) decodeDocumentUpload(contextValue *gin.Context) (result application.IngestUploadedDocumentsRequest, resultErr error) {
	contextValue.Request.Body = http.MaxBytesReader(contextValue.Writer, contextValue.Request.Body, handler.maxBodyBytes)
	reader, err := contextValue.Request.MultipartReader()
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("decode multipart body: %w", err)
	}
	values := make(map[string]string)
	files := make([]ports.StoredUpload, 0, 1)
	keepFiles := false
	defer func() {
		if keepFiles {
			return
		}
		resultErr = errors.Join(resultErr, handler.deleteStoredUploads(files))
	}()

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("read multipart body: %w", err)
		}
		field := part.FormName()
		filename := part.FileName()
		if field == "file" || field == "files" {
			if filename == "" {
				_ = part.Close()
				continue
			}
			if len(files) >= maxUploadFiles {
				_ = part.Close()
				return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("at most %d files may be uploaded at once", maxUploadFiles)
			}
			stored, saveErr := handler.persistUploadPart(contextValue.Request.Context(), part, filename)
			closeErr := part.Close()
			if saveErr != nil {
				return application.IngestUploadedDocumentsRequest{}, errors.Join(saveErr, closeErr)
			}
			files = append(files, stored)
			if closeErr != nil {
				return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("close multipart file %q: %w", filename, closeErr)
			}
			if stored.Size == 0 {
				return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("file %q must not be empty", stored.Filename)
			}
			continue
		}
		if filename != "" {
			_ = part.Close()
			return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("unknown multipart file field %q", field)
		}
		if _, allowed := allowedUploadValueFields[field]; !allowed {
			_ = part.Close()
			return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("unknown multipart field %q", field)
		}
		if _, exists := values[field]; exists {
			_ = part.Close()
			return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("multipart field %q must be provided once", field)
		}
		value, readErr := readUploadFormValue(part)
		closeErr := part.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("read multipart field %q: %w", field, err)
		}
		values[field] = value
	}
	if len(files) == 0 {
		return application.IngestUploadedDocumentsRequest{}, fmt.Errorf("at least one file is required")
	}

	size, err := optionalFormInteger(values, "size")
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}
	overlap, err := optionalFormInteger(values, "overlap")
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}
	parentSize, err := optionalFormInteger(values, "parent_size")
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}
	maxTokens, err := optionalFormInteger(values, "max_tokens")
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}
	metadata, err := uploadMetadata(values)
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}
	source, err := uploadDocumentSource(values)
	if err != nil {
		return application.IngestUploadedDocumentsRequest{}, err
	}

	keepFiles = true
	return application.IngestUploadedDocumentsRequest{
		Collection:   strings.TrimSpace(values["collection"]),
		DocumentType: application.IngestionDocumentType(strings.TrimSpace(values["document_type"])),
		Files:        files,
		Preprocessing: domain.PreprocessingOptions{
			Strategy: strings.TrimSpace(values["strategy"]),
		},
		Chunking: domain.ChunkingOptions{
			Size:       size,
			Overlap:    overlap,
			ParentSize: parentSize,
			MaxTokens:  maxTokens,
		},
		Source:   source,
		Metadata: metadata,
	}, nil
}

var allowedUploadValueFields = map[string]struct{}{
	"collection":    {},
	"document_type": {},
	"strategy":      {},
	"size":          {},
	"overlap":       {},
	"parent_size":   {},
	"max_tokens":    {},
	"metadata":      {},
	"source_type":   {},
	"source_uri":    {},
	"source_path":   {},
	"page":          {},
	"section":       {},
}

func (handler *handler) persistUploadPart(ctx context.Context, part *multipart.Part, filename string) (ports.StoredUpload, error) {
	buffered := bufio.NewReaderSize(part, 64<<10)
	prefix, err := buffered.Peek(512)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		return ports.StoredUpload{}, fmt.Errorf("read upload signature %q: %w", filename, err)
	}
	contentType := uploadContentType(part.Header.Get("Content-Type"), filename, prefix)
	stored, err := handler.uploadStore.Save(ctx, ports.SaveUploadRequest{
		Filename: filename,
		MIMEType: contentType,
		Content:  buffered,
	})
	if err != nil {
		return ports.StoredUpload{}, fmt.Errorf("persist upload %q: %w", filename, err)
	}
	return stored, nil
}

func readUploadFormValue(source io.Reader) (string, error) {
	limited := &io.LimitedReader{R: source, N: maxUploadFormFieldBytes + 1}
	var value strings.Builder
	buffer := make([]byte, 32<<10)
	if _, err := io.CopyBuffer(&value, limited, buffer); err != nil {
		return "", err
	}
	if value.Len() > maxUploadFormFieldBytes {
		return "", fmt.Errorf("multipart field exceeds %d bytes", maxUploadFormFieldBytes)
	}
	return value.String(), nil
}

func optionalFormInteger(values map[string]string, key string) (int, error) {
	value, exists := values[key]
	if !exists {
		return 0, nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("multipart field %q must be an integer", key)
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("multipart field %q must be an integer: %w", key, err)
	}
	return parsed, nil
}

func uploadMetadata(values map[string]string) (map[string]any, error) {
	value, exists := values["metadata"]
	if !exists || strings.TrimSpace(value) == "" {
		return nil, nil
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var metadata map[string]any
	if err := decoder.Decode(&metadata); err != nil {
		return nil, fmt.Errorf("multipart field %q must contain a JSON object: %w", "metadata", err)
	}
	if metadata == nil {
		return nil, fmt.Errorf("multipart field %q must contain a JSON object", "metadata")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("multipart field %q must contain one JSON object", "metadata")
	}
	return metadata, nil
}

func uploadDocumentSource(values map[string]string) (domain.DocumentSource, error) {
	page, err := optionalFormIntegerPointer(values, "page")
	if err != nil {
		return domain.DocumentSource{}, err
	}
	sourceType := strings.TrimSpace(values["source_type"])
	if sourceType == "" {
		sourceType = "upload"
	}
	return domain.DocumentSource{
		Type:    sourceType,
		URI:     strings.TrimSpace(values["source_uri"]),
		Path:    strings.TrimSpace(values["source_path"]),
		Page:    page,
		Section: strings.TrimSpace(values["section"]),
	}, nil
}

func optionalFormIntegerPointer(values map[string]string, key string) (*int, error) {
	value, exists := values[key]
	if !exists {
		return nil, nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("multipart field %q must be an integer", key)
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return nil, fmt.Errorf("multipart field %q must be an integer: %w", key, err)
	}
	return &parsed, nil
}

func uploadContentType(contentType, filename string, prefix []byte) string {
	contentType = strings.TrimSpace(contentType)
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType != "" && mediaType != "application/octet-stream" {
		return mediaType
	}
	if extensionType := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename))); extensionType != "" {
		if mediaType, _, err := mime.ParseMediaType(extensionType); err == nil {
			return mediaType
		}
	}
	if len(prefix) == 0 {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(http.DetectContentType(prefix[:min(len(prefix), 512)]))
	if err != nil {
		return "application/octet-stream"
	}
	return mediaType
}

func (handler *handler) deleteStoredUploads(files []ports.StoredUpload) error {
	if handler.uploadStore == nil {
		return nil
	}
	var result error
	for _, file := range files {
		if strings.TrimSpace(file.Key) == "" {
			continue
		}
		result = errors.Join(result, handler.uploadStore.Delete(context.Background(), file.Key))
	}
	return result
}
