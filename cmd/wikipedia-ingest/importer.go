package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
)

const datasetName = "wikipedia-monthly-zh"

var errImportLimitReached = errors.New("import document limit reached")

type importConfig struct {
	DatasetURL               string
	DatasetDir               string
	ServiceURL               string
	QdrantURL                string
	QdrantAPIKey             string
	QdrantCollection         string
	StartPart                int
	PartCount                int
	SkipRows                 int64
	MaxDocuments             int
	BatchSize                int
	Concurrency              int
	MaxAttempts              int
	RetryBackoff             time.Duration
	MaxBatchBytes            int64
	MaxDownloadBytes         int64
	DownloadDir              string
	KeepDownloads            bool
	DryRun                   bool
	ValidatePipeline         bool
	DeferIndexing            bool
	RestoreIndexingThreshold int
	CheckpointFile           string
	QuarantineFile           string
	WaitForTasks             bool
	PollInterval             time.Duration
	TaskTimeout              time.Duration
	RequestTimeout           time.Duration
}

func (config importConfig) Validate() error {
	if directory := strings.TrimSpace(config.DatasetDir); directory != "" {
		info, err := os.Stat(directory)
		if err != nil {
			return fmt.Errorf("inspect dataset directory: %w", err)
		}
		if !info.IsDir() {
			return errors.New("dataset-dir must be a directory")
		}
	} else {
		if _, err := parseBaseURL(config.DatasetURL, "dataset URL"); err != nil {
			return err
		}
	}
	if !config.DryRun {
		if _, err := parseBaseURL(config.ServiceURL, "service URL"); err != nil {
			return err
		}
	}
	if config.DeferIndexing {
		if config.DryRun {
			return errors.New("defer-indexing cannot be used with dry-run")
		}
		if _, err := parseBaseURL(config.QdrantURL, "Qdrant URL"); err != nil {
			return err
		}
		if strings.TrimSpace(config.QdrantCollection) == "" {
			return errors.New("qdrant-collection is required when defer-indexing is enabled")
		}
		if config.RestoreIndexingThreshold <= 0 {
			return errors.New("restore-indexing-threshold must be positive")
		}
		if strings.TrimSpace(config.CheckpointFile) == "" {
			return errors.New("defer-indexing requires a checkpoint file")
		}
	}
	if config.StartPart < 0 || config.PartCount <= 0 {
		return errors.New("start-part must be non-negative and part-count must be positive")
	}
	if config.SkipRows < 0 {
		return errors.New("skip-rows must not be negative")
	}
	if config.MaxDocuments <= 0 || config.BatchSize <= 0 || config.Concurrency <= 0 {
		return errors.New("max-documents, batch-size, and concurrency must be positive")
	}
	if config.MaxAttempts <= 0 || config.MaxAttempts > 10 || config.RetryBackoff <= 0 {
		return errors.New("max-attempts must be between 1 and 10 and retry-backoff must be positive")
	}
	if config.MaxBatchBytes <= 0 || config.MaxDownloadBytes <= 0 {
		return errors.New("max-batch-bytes and max-download-bytes must be positive")
	}
	if config.PollInterval <= 0 || config.TaskTimeout <= 0 || config.RequestTimeout <= 0 {
		return errors.New("poll-interval, task-timeout, and request-timeout must be positive")
	}
	if !config.DryRun && strings.TrimSpace(config.CheckpointFile) != "" && !config.WaitForTasks {
		return errors.New("checkpoint-file requires wait=true so progress is saved only after task completion")
	}
	return nil
}

type wikipediaRow struct {
	ID    *string `parquet:"id,optional"`
	URL   *string `parquet:"url,optional"`
	Title *string `parquet:"title,optional"`
	Text  *string `parquet:"text,optional"`
}

type importer struct {
	config     importConfig
	client     *http.Client
	output     io.Writer
	validator  *wikipediaPipelineValidator
	checkpoint *checkpointManager
	outputMu   sync.Mutex
}

type importStats struct {
	RowsRead          int64
	RowsSkipped       int64
	DocumentsSelected int
	DocumentsRejected int
	BatchesSubmitted  int
	PartsProcessed    int
	InputCharacters   int64
	Sections          int64
	Parents           int64
	Chunks            int64
}

func newImporter(config importConfig, output io.Writer) *importer {
	return &importer{
		config:    config,
		client:    &http.Client{Timeout: config.RequestTimeout},
		output:    output,
		validator: newWikipediaPipelineValidator(),
	}
}

func (importer *importer) Run(ctx context.Context) error {
	quarantine, err := openQuarantineWriter(importer.config.QuarantineFile)
	if err != nil {
		return err
	}
	defer func() { _ = quarantine.Close() }()
	checkpoint, checkpointState, err := openCheckpoint(importer.config)
	if err != nil {
		return err
	}
	importer.checkpoint = checkpoint
	bulkManager, err := newQdrantBulkManager(importer.config, importer.client)
	if err != nil {
		return err
	}
	if checkpointState.DatasetComplete {
		if bulkManager != nil {
			importer.logf("restoring qdrant indexing collection=%s threshold=%d checkpoint_complete=true\n",
				importer.config.QdrantCollection, importer.config.RestoreIndexingThreshold)
			if err := bulkManager.Restore(ctx); err != nil {
				return err
			}
		}
		importer.logf("checkpoint complete file=%s documents=%d batches=%d rows=%d\n",
			importer.config.CheckpointFile, checkpointState.CompletedDocuments, checkpointState.CompletedBatches, checkpointState.NextSkipRows)
		return nil
	}
	if bulkManager != nil {
		importer.logf("preparing qdrant bulk import collection=%s indexing_threshold=0 payload_index=_system.document_id\n",
			importer.config.QdrantCollection)
		if err := bulkManager.Prepare(ctx); err != nil {
			return err
		}
	}
	initialCompleted := checkpointState.CompletedDocuments
	remainingDocuments := int64(importer.config.MaxDocuments) - initialCompleted
	if remainingDocuments <= 0 {
		if bulkManager != nil {
			importer.logf("qdrant indexing remains deferred collection=%s target_reached=true\n", importer.config.QdrantCollection)
		}
		importer.logf("checkpoint target reached file=%s documents=%d target=%d rows=%d; increase -max-documents to continue\n",
			importer.config.CheckpointFile, initialCompleted, importer.config.MaxDocuments, checkpointState.NextSkipRows)
		return nil
	}
	if checkpoint != nil && checkpointState.NextSkipRows > importer.config.SkipRows {
		importer.logf("resuming checkpoint=%s completed_documents=%d completed_batches=%d next_skip_rows=%d target=%d\n",
			importer.config.CheckpointFile, initialCompleted, checkpointState.CompletedBatches, checkpointState.NextSkipRows, importer.config.MaxDocuments)
	}
	downloadDirectory := ""
	cleanup := func() {}
	if strings.TrimSpace(importer.config.DatasetDir) == "" {
		var err error
		downloadDirectory, cleanup, err = importer.prepareDownloadDirectory()
		if err != nil {
			return err
		}
	}
	defer cleanup()

	stats := importStats{}
	var dispatcher *batchDispatcher
	if !importer.config.DryRun {
		dispatcher = newBatchDispatcher(ctx, importer, importer.config.Concurrency, int(initialCompleted))
		defer func() {
			dispatcher.Cancel()
			_ = dispatcher.Close()
		}()
	}
	remainingSkip := checkpointState.NextSkipRows
	selectionLimit := importer.config.MaxDocuments
	if checkpoint != nil {
		selectionLimit = int(remainingDocuments)
	}
	seenDocumentIDs := make(map[string]struct{}, selectionLimit)
	batch := make([]domain.Document, 0, importer.config.BatchSize)
	batchBytes := int64(0)
	batchCursor := int64(0)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if importer.config.DryRun {
			importer.logf("dry-run batch=%d documents=%d first=%q last=%q bytes=%d\n",
				stats.BatchesSubmitted+1, len(batch), batch[0].Title, batch[len(batch)-1].Title, batchBytes)
		} else {
			job := batchJob{
				Number:         stats.BatchesSubmitted + 1,
				Documents:      append([]domain.Document(nil), batch...),
				Bytes:          batchBytes,
				RowsReadCursor: batchCursor,
			}
			if err := dispatcher.Dispatch(ctx, job); err != nil {
				return err
			}
		}
		stats.BatchesSubmitted++
		batch = batch[:0]
		batchBytes = 0
		batchCursor = 0
		return nil
	}

	limitReached := false
	for offset := 0; offset < importer.config.PartCount; offset++ {
		partNumber := importer.config.StartPart + offset
		partName := fmt.Sprintf("train_part_%03d.parquet", partNumber)
		partPath := ""
		partReference := ""
		removePart := false
		if directory := strings.TrimSpace(importer.config.DatasetDir); directory != "" {
			partPath = filepath.Join(directory, partName)
			info, err := os.Stat(partPath)
			if err != nil {
				return fmt.Errorf("inspect local parquet part %s: %w", partName, err)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("local parquet part %s is not a regular file", partName)
			}
			absolutePath, err := filepath.Abs(partPath)
			if err != nil {
				return fmt.Errorf("resolve local parquet part %s: %w", partName, err)
			}
			partReference = (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolutePath)}).String()
			importer.logf("opened local part=%s bytes=%d path=%s\n", partName, info.Size(), absolutePath)
		} else {
			var err error
			var size int64
			partReference, err = resolveURL(importer.config.DatasetURL, partName)
			if err != nil {
				return err
			}
			partPath, size, err = importer.downloadPart(ctx, downloadDirectory, partName, partReference)
			if err != nil {
				return err
			}
			removePart = !importer.config.KeepDownloads
			if importer.config.KeepDownloads {
				importer.logf("downloaded part=%s bytes=%d path=%s\n", partName, size, partPath)
			} else {
				importer.logf("downloaded part=%s bytes=%d\n", partName, size)
			}
		}
		stats.PartsProcessed++

		readErr := importer.readPart(ctx, partPath, partName, partReference, &remainingSkip, &stats, func(document domain.Document) error {
			if _, duplicate := seenDocumentIDs[document.ID]; duplicate {
				stats.RowsSkipped++
				return nil
			}
			if importer.config.ValidatePipeline {
				validation, err := importer.validator.Validate(ctx, document)
				if err != nil {
					stats.DocumentsRejected++
					stats.RowsSkipped++
					if quarantineErr := quarantine.Write(document, err); quarantineErr != nil {
						return quarantineErr
					}
					importer.logf("quarantined part=%s row=%v id=%s title=%q error=%v\n",
						document.Metadata["dataset_part"], document.Metadata["dataset_row"], document.ID, document.Title, err)
					return nil
				}
				stats.InputCharacters += int64(validation.InputCharacters)
				stats.Sections += int64(validation.Sections)
				stats.Parents += int64(validation.Parents)
				stats.Chunks += int64(validation.Chunks)
			}
			encoded, err := json.Marshal(document)
			if err != nil {
				return fmt.Errorf("encode document %q: %w", document.ID, err)
			}
			documentBytes := int64(len(encoded))
			if documentBytes > importer.config.MaxBatchBytes {
				stats.RowsSkipped++
				stats.DocumentsRejected++
				reason := fmt.Errorf("encoded document size %d exceeds batch byte limit %d", documentBytes, importer.config.MaxBatchBytes)
				if quarantineErr := quarantine.Write(document, reason); quarantineErr != nil {
					return quarantineErr
				}
				importer.logf("skipped oversized document id=%s bytes=%d\n", document.ID, documentBytes)
				return nil
			}
			if len(batch) > 0 && (len(batch) >= importer.config.BatchSize || batchBytes+documentBytes > importer.config.MaxBatchBytes) {
				if err := flush(); err != nil {
					return err
				}
			}
			seenDocumentIDs[document.ID] = struct{}{}
			batch = append(batch, document)
			batchBytes += documentBytes
			batchCursor = stats.RowsRead
			stats.DocumentsSelected++
			if stats.DocumentsSelected >= selectionLimit {
				return errImportLimitReached
			}
			return nil
		})
		if removePart {
			readErr = errors.Join(readErr, os.Remove(partPath))
		}
		if readErr != nil && !errors.Is(readErr, errImportLimitReached) {
			return readErr
		}
		if errors.Is(readErr, errImportLimitReached) {
			limitReached = true
			break
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if dispatcher != nil {
		if err := dispatcher.Close(); err != nil {
			return err
		}
	}
	datasetComplete := !limitReached
	if checkpoint != nil && datasetComplete {
		if err := checkpoint.MarkDatasetComplete(stats.RowsRead); err != nil {
			return err
		}
	}
	if bulkManager != nil {
		if datasetComplete {
			importer.logf("restoring qdrant indexing collection=%s threshold=%d dataset_complete=true\n",
				importer.config.QdrantCollection, importer.config.RestoreIndexingThreshold)
			if err := bulkManager.Restore(ctx); err != nil {
				return err
			}
		} else {
			importer.logf("qdrant indexing remains deferred collection=%s dataset_complete=false\n", importer.config.QdrantCollection)
		}
	}
	cumulativeDocuments := initialCompleted + int64(stats.DocumentsSelected)
	importer.logf("finished dataset=%s parts=%d rows=%d selected=%d cumulative=%d rejected=%d skipped=%d batches=%d sections=%d parents=%d chunks=%d input_chars=%d concurrency=%d dataset_complete=%t\n",
		datasetName, stats.PartsProcessed, stats.RowsRead, stats.DocumentsSelected, cumulativeDocuments, stats.DocumentsRejected, stats.RowsSkipped,
		stats.BatchesSubmitted, stats.Sections, stats.Parents, stats.Chunks, stats.InputCharacters, importer.config.Concurrency, datasetComplete)
	return nil
}

func (importer *importer) logf(format string, values ...any) {
	importer.outputMu.Lock()
	defer importer.outputMu.Unlock()
	_, _ = fmt.Fprintf(importer.output, format, values...)
}

func (importer *importer) prepareDownloadDirectory() (string, func(), error) {
	if directory := strings.TrimSpace(importer.config.DownloadDir); directory != "" {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return "", nil, fmt.Errorf("create download directory: %w", err)
		}
		return directory, func() {}, nil
	}
	directory, err := os.MkdirTemp("", "retrieval-wikipedia-ingest-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temporary download directory: %w", err)
	}
	cleanup := func() {
		if !importer.config.KeepDownloads {
			_ = os.RemoveAll(directory)
		}
	}
	return directory, cleanup, nil
}

func (importer *importer) downloadPart(ctx context.Context, directory, partName, sourceURL string) (string, int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return "", 0, fmt.Errorf("create parquet request: %w", err)
	}
	response, err := importer.client.Do(request)
	if err != nil {
		return "", 0, fmt.Errorf("download %s: %w", partName, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("download %s: unexpected HTTP status %s", partName, response.Status)
	}
	if response.ContentLength > importer.config.MaxDownloadBytes {
		return "", 0, fmt.Errorf("download %s: content length %d exceeds limit %d", partName, response.ContentLength, importer.config.MaxDownloadBytes)
	}
	file, err := os.CreateTemp(directory, partName+"-*")
	if err != nil {
		return "", 0, fmt.Errorf("create temporary parquet file: %w", err)
	}
	path := file.Name()
	keep := false
	defer func() {
		_ = file.Close()
		if !keep {
			_ = os.Remove(path)
		}
	}()
	written, copyErr := io.Copy(file, io.LimitReader(response.Body, importer.config.MaxDownloadBytes+1))
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return "", 0, fmt.Errorf("store %s: %w", partName, err)
	}
	if written > importer.config.MaxDownloadBytes {
		return "", 0, fmt.Errorf("download %s exceeds limit %d", partName, importer.config.MaxDownloadBytes)
	}
	keep = true
	return path, written, nil
}

func (importer *importer) readPart(
	ctx context.Context,
	path, partName, partURL string,
	remainingSkip *int64,
	stats *importStats,
	handle func(domain.Document) error,
) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", partName, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("inspect %s: %w", partName, err)
	}
	if _, err := parquet.OpenFile(file, info.Size()); err != nil {
		_ = file.Close()
		return fmt.Errorf("open parquet %s: %w", partName, err)
	}
	reader := parquet.NewGenericReader[wikipediaRow](file)
	rows := make([]wikipediaRow, 64)
	var result error
	partRowIndex := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			result = err
			break
		}
		count, readErr := reader.Read(rows)
		for index := 0; index < count; index++ {
			stats.RowsRead++
			currentRowIndex := partRowIndex
			partRowIndex++
			if *remainingSkip > 0 {
				*remainingSkip--
				stats.RowsSkipped++
				continue
			}
			document, ok := wikipediaDocument(rows[index], partName, partURL, currentRowIndex)
			if !ok {
				stats.RowsSkipped++
				continue
			}
			if err := handle(document); err != nil {
				result = err
				break
			}
		}
		if result != nil {
			break
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			result = fmt.Errorf("read parquet %s: %w", partName, readErr)
			break
		}
	}
	result = errors.Join(result, reader.Close(), file.Close())
	return result
}

func wikipediaDocument(row wikipediaRow, partName, partURL string, rowIndex int64) (domain.Document, bool) {
	text := pointerText(row.Text)
	if text == "" {
		return domain.Document{}, false
	}
	title := pointerText(row.Title)
	articleURL := pointerText(row.URL)
	rowID := pointerText(row.ID)
	documentID := wikipediaDocumentID(rowID, articleURL, title)
	metadata := map[string]any{
		"content_type":      "encyclopedia",
		"content_subtype":   "wikipedia_article",
		"retrieval_intents": []string{"factoid", "definition", "conceptual", "reference"},
		"language":          "zh",
		"authority":         "community",
		"dataset":           datasetName,
		"dataset_part":      partName,
		"dataset_row":       rowIndex,
	}
	if rowID != "" {
		metadata["dataset_row_id"] = rowID
	}
	if title != "" {
		metadata["entity_name"] = title
	}
	return domain.Document{
		ID:       documentID,
		URI:      articleURL,
		Title:    title,
		Content:  text,
		MIMEType: "text/plain",
		Source: &domain.DocumentSource{
			Type:     "dataset",
			URI:      partURL,
			Path:     partName + "#row=" + strconv.FormatInt(rowIndex, 10),
			Filename: partName,
		},
		Metadata: metadata,
	}, true
}

func wikipediaDocumentID(rowID, articleURL, title string) string {
	if rowID = strings.TrimSpace(rowID); rowID != "" {
		return "wikipedia-zh-" + rowID
	}
	hash := sha256.Sum256([]byte(articleURL + "\x00" + title))
	return "wikipedia-zh-" + hex.EncodeToString(hash[:16])
}

func pointerText(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func (importer *importer) submitBatch(ctx context.Context, documents []domain.Document) (domain.IngestionTask, error) {
	payload := application.IngestDocumentsRequest{
		DocumentType: application.IngestionDocumentTypeWikipedia,
		Documents:    documents,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("encode ingestion batch: %w", err)
	}
	endpoint, err := resolveURL(importer.config.ServiceURL, "api/v1/documents")
	if err != nil {
		return domain.IngestionTask{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("create ingestion request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := importer.client.Do(request)
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("submit ingestion batch: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return domain.IngestionTask{}, decodeAPIError(response, "submit ingestion batch")
	}
	var result application.IngestDocumentsResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return domain.IngestionTask{}, fmt.Errorf("decode ingestion response: %w", err)
	}
	if strings.TrimSpace(result.Task.ID) == "" {
		return domain.IngestionTask{}, errors.New("ingestion response did not include a task ID")
	}
	return result.Task, nil
}

func (importer *importer) waitForTask(ctx context.Context, taskID string) error {
	taskContext, cancel := context.WithTimeout(ctx, importer.config.TaskTimeout)
	defer cancel()
	ticker := time.NewTicker(importer.config.PollInterval)
	defer ticker.Stop()
	var lastStatus domain.IngestionTaskStatus
	for {
		task, found, err := importer.findTask(taskContext, taskID)
		if err != nil {
			if waitErr := taskWaitContextError(taskID, lastStatus, taskContext.Err()); waitErr != nil {
				return waitErr
			}
			return err
		}
		if found {
			lastStatus = task.Status
			switch task.Status {
			case domain.IngestionTaskCompleted:
				return nil
			case domain.IngestionTaskFailed:
				return fmt.Errorf("ingestion task %s failed: %s", taskID, task.Error)
			}
		}
		select {
		case <-taskContext.Done():
			return taskWaitError(taskID, lastStatus, taskContext.Err())
		case <-ticker.C:
		}
	}
}

type taskInProgressError struct {
	taskID string
	status domain.IngestionTaskStatus
	cause  error
}

func (err *taskInProgressError) Error() string {
	return fmt.Sprintf("wait for ingestion task %s: timed out while task remained %s: %v", err.taskID, err.status, err.cause)
}

func (err *taskInProgressError) Unwrap() error {
	return err.cause
}

func taskWaitContextError(taskID string, lastStatus domain.IngestionTaskStatus, cause error) error {
	if cause == nil {
		return nil
	}
	return taskWaitError(taskID, lastStatus, cause)
}

func taskWaitError(taskID string, lastStatus domain.IngestionTaskStatus, cause error) error {
	if errors.Is(cause, context.DeadlineExceeded) &&
		(lastStatus == domain.IngestionTaskQueued || lastStatus == domain.IngestionTaskRunning) {
		return &taskInProgressError{taskID: taskID, status: lastStatus, cause: cause}
	}
	return fmt.Errorf("wait for ingestion task %s: %w", taskID, cause)
}

func (importer *importer) findTask(ctx context.Context, taskID string) (domain.IngestionTask, bool, error) {
	endpoint, err := resolveURL(importer.config.ServiceURL, "api/v1/tasks?limit=500")
	if err != nil {
		return domain.IngestionTask{}, false, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.IngestionTask{}, false, fmt.Errorf("create task request: %w", err)
	}
	response, err := importer.client.Do(request)
	if err != nil {
		return domain.IngestionTask{}, false, fmt.Errorf("list ingestion tasks: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return domain.IngestionTask{}, false, decodeAPIError(response, "list ingestion tasks")
	}
	var result application.ListIngestionTasksResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return domain.IngestionTask{}, false, fmt.Errorf("decode ingestion tasks: %w", err)
	}
	for _, task := range result.Tasks {
		if task.ID == taskID {
			return task, true, nil
		}
	}
	return domain.IngestionTask{}, false, nil
}

func decodeAPIError(response *http.Response, action string) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil && payload.Error.Message != "" {
		return fmt.Errorf("%s: HTTP %d %s: %s", action, response.StatusCode, payload.Error.Code, payload.Error.Message)
	}
	return fmt.Errorf("%s: HTTP %d: %s", action, response.StatusCode, strings.TrimSpace(string(body)))
}

func resolveURL(base, reference string) (string, error) {
	parsed, err := parseBaseURL(base, "base URL")
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	resolved, err := parsed.Parse(reference)
	if err != nil {
		return "", fmt.Errorf("resolve URL %q: %w", reference, err)
	}
	return resolved.String(), nil
}

func parseBaseURL(value, label string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("%s must be an absolute HTTP URL", label)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("%s must use HTTP or HTTPS", label)
	}
	return parsed, nil
}
