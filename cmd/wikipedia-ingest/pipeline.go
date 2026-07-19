package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	chunkersmart "github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
)

type pipelineValidation struct {
	InputCharacters int
	Sections        int
	Parents         int
	Chunks          int
}

type wikipediaPipelineValidator struct {
	preprocessor  *preprocessorsmart.Preprocessor
	chunker       *chunkersmart.Chunker
	preprocessing domain.PreprocessingOptions
	chunking      domain.ChunkingOptions
}

func newWikipediaPipelineValidator() *wikipediaPipelineValidator {
	preprocessing, chunking := application.WikipediaProfileDefaults()
	return &wikipediaPipelineValidator{
		preprocessor: preprocessorsmart.New(preprocessorsmart.Config{MaxExtractedBytes: 32 << 20}),
		chunker: chunkersmart.New(chunkersmart.Config{
			DefaultSize:       800,
			DefaultOverlap:    120,
			DefaultParentSize: 2400,
		}),
		preprocessing: preprocessing,
		chunking:      chunking,
	}
}

func (validator *wikipediaPipelineValidator) Validate(ctx context.Context, document domain.Document) (pipelineValidation, error) {
	preprocessed, err := validator.preprocessor.Preprocess(ctx, document, validator.preprocessing)
	if err != nil {
		return pipelineValidation{}, err
	}
	chunks, err := validator.chunker.Chunk(ctx, preprocessed, validator.chunking)
	if err != nil {
		return pipelineValidation{}, err
	}
	parents := make(map[*domain.ParentChunk]struct{})
	for _, chunk := range chunks {
		if chunk.Parent != nil {
			parents[chunk.Parent] = struct{}{}
		}
	}
	return pipelineValidation{
		InputCharacters: utf8.RuneCountInString(document.Content),
		Sections:        len(preprocessed.Sections),
		Parents:         len(parents),
		Chunks:          len(chunks),
	}, nil
}

type quarantineRecord struct {
	Timestamp  time.Time `json:"timestamp"`
	Dataset    string    `json:"dataset"`
	Part       string    `json:"part"`
	Row        int64     `json:"row"`
	DocumentID string    `json:"document_id"`
	Title      string    `json:"title,omitempty"`
	URL        string    `json:"url,omitempty"`
	Reason     string    `json:"reason"`
}

type quarantineWriter struct {
	file    *os.File
	encoder *json.Encoder
	mu      sync.Mutex
}

func openQuarantineWriter(path string) (*quarantineWriter, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve quarantine file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolutePath), 0o755); err != nil {
		return nil, fmt.Errorf("create quarantine directory: %w", err)
	}
	file, err := os.OpenFile(absolutePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open quarantine file: %w", err)
	}
	return &quarantineWriter{file: file, encoder: json.NewEncoder(file)}, nil
}

func (writer *quarantineWriter) Write(document domain.Document, reason error) error {
	if writer == nil {
		return nil
	}
	part, _ := document.Metadata["dataset_part"].(string)
	row, _ := document.Metadata["dataset_row"].(int64)
	record := quarantineRecord{
		Timestamp:  time.Now().UTC(),
		Dataset:    datasetName,
		Part:       part,
		Row:        row,
		DocumentID: document.ID,
		Title:      document.Title,
		URL:        document.URI,
		Reason:     reason.Error(),
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if err := writer.encoder.Encode(record); err != nil {
		return fmt.Errorf("append quarantine record: %w", err)
	}
	return writer.file.Sync()
}

func (writer *quarantineWriter) Close() error {
	if writer == nil {
		return nil
	}
	return writer.file.Close()
}
