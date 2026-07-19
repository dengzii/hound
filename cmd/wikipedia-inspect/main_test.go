package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
)

func TestRunCLIInspectsWikipediaParquet(t *testing.T) {
	parquetPath := writeTestParquet(t)
	var output bytes.Buffer
	var stderr bytes.Buffer
	err := runCLI(context.Background(), []string{
		"-source", parquetPath,
		"-articles", "1",
		"-min-chars", "0",
		"-size", "40",
		"-overlap", "5",
		"-parent-size", "80",
		"-preview", "80",
		"-json",
	}, &output, &stderr)
	if err != nil {
		t.Fatalf("inspect parquet: %v\nstderr: %s", err, stderr.String())
	}
	var report inspectionReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, output.String())
	}
	if report.RowsRead != 1 || len(report.Articles) != 1 {
		t.Fatalf("unexpected selection: %#v", report)
	}
	article := report.Articles[0]
	if article.ID != "wikipedia-zh-42" || article.Title != "测试条目" || article.Strategy != "wikipedia" {
		t.Fatalf("unexpected article: %#v", article)
	}
	if len(article.Sections) != 3 || metadataText(article.Sections[0].Metadata, "wikipedia_section_kind") != "lead" {
		t.Fatalf("unexpected sections: %#v", article.Sections)
	}
	if strings.HasPrefix(article.Sections[0].Preview, "测试条目 测试条目") {
		t.Fatalf("repeated title was not removed: %q", article.Sections[0].Preview)
	}
	if article.Statistics.ChunkCount < 3 || article.Statistics.ParentCount == 0 || article.Statistics.MaximumChunkChars > 40 {
		t.Fatalf("unexpected chunk statistics: %#v", article.Statistics)
	}
	for _, chunk := range article.Chunks {
		if metadataText(chunk.Metadata, "chunking_strategy") != "wikipedia" {
			t.Fatalf("chunk does not use Wikipedia strategy: %#v", chunk)
		}
	}
}

func TestRunCLIDownloadsHTTPParquet(t *testing.T) {
	parquetPath := writeTestParquet(t)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.ServeFile(response, request, parquetPath)
	}))
	defer server.Close()
	var output bytes.Buffer
	if err := runCLI(context.Background(), []string{
		"-source", server.URL + "/train_part_000.parquet",
		"-articles", "1",
		"-min-chars", "0",
		"-preview", "0",
		"-json",
	}, &output, &bytes.Buffer{}); err != nil {
		t.Fatalf("inspect HTTP parquet: %v", err)
	}
	var report inspectionReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.Source != server.URL+"/train_part_000.parquet" || len(report.Articles) != 1 {
		t.Fatalf("unexpected HTTP report: %#v", report)
	}
}

func TestRunCLISelectsRowsAfterSkipAndMinimumLengthFilters(t *testing.T) {
	shortText := "太短"
	emptyText := "  "
	selectedText := strings.Repeat("有效正文。", 12)
	rows := []wikipediaRow{
		wikipediaTestRow("skip-me", "跳过条目", strings.Repeat("跳过正文。", 12)),
		{ID: textPointer("empty"), Title: textPointer("空条目"), Text: &emptyText},
		wikipediaTestRow("short", "短条目", shortText),
		wikipediaTestRow("selected", "选中条目", selectedText),
	}
	parquetPath := writeWikipediaRows(t, rows)
	var output bytes.Buffer
	if err := runCLI(context.Background(), []string{
		"-source", parquetPath,
		"-skip-rows", "1",
		"-articles", "1",
		"-min-chars", "20",
		"-json",
	}, &output, &bytes.Buffer{}); err != nil {
		t.Fatalf("inspect selected row: %v", err)
	}
	var report inspectionReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.RowsRead != 4 || report.RowsSkipped != 3 || len(report.Articles) != 1 {
		t.Fatalf("unexpected row counters: %#v", report)
	}
	if article := report.Articles[0]; article.Row != 3 || article.ID != "wikipedia-zh-selected" || article.Title != "选中条目" {
		t.Fatalf("unexpected selected article: %#v", article)
	}
}

func TestRunCLIReturnsErrorWhenNoArticleMatches(t *testing.T) {
	parquetPath := writeWikipediaRows(t, []wikipediaRow{
		wikipediaTestRow("short", "短条目", "太短"),
		{ID: textPointer("empty"), Text: textPointer("  ")},
	})
	err := runCLI(context.Background(), []string{
		"-source", parquetPath,
		"-articles", "2",
		"-min-chars", "100",
	}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no Wikipedia articles matching the selected range and minimum length") {
		t.Fatalf("expected no matching articles error, got %v", err)
	}
}

func TestRunCLITextReport(t *testing.T) {
	parquetPath := writeTestParquet(t)
	var output bytes.Buffer
	if err := runCLI(context.Background(), []string{
		"-source", parquetPath,
		"-articles", "1",
		"-min-chars", "0",
		"-size", "40",
		"-overlap", "5",
		"-parent-size", "80",
		"-preview", "30",
	}, &output, &bytes.Buffer{}); err != nil {
		t.Fatalf("render text report: %v", err)
	}
	for _, expected := range []string{
		"source=", "rows_read=1", "articles=1", "ARTICLE 1", "id=wikipedia-zh-42",
		"result sections=", "SECTION 0", "PARENT 0", "CHUNK 0", "kind=\"lead\"",
	} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("text report does not contain %q:\n%s", expected, output.String())
		}
	}
}

func TestRunCLIRejectsInvalidSources(t *testing.T) {
	invalidParquet := filepath.Join(t.TempDir(), "invalid.parquet")
	if err := os.WriteFile(invalidParquet, []byte("not parquet"), 0o600); err != nil {
		t.Fatalf("write invalid parquet: %v", err)
	}
	tests := []struct {
		name       string
		source     string
		errorMatch string
	}{
		{name: "unsupported scheme", source: "s3://bucket/train.parquet", errorMatch: "unsupported source URL scheme"},
		{name: "missing file", source: filepath.Join(t.TempDir(), "missing.parquet"), errorMatch: "inspect parquet source"},
		{name: "directory", source: t.TempDir(), errorMatch: "is a directory"},
		{name: "invalid parquet", source: invalidParquet, errorMatch: "open parquet source"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := runCLI(context.Background(), []string{"-source", test.source}, &bytes.Buffer{}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), test.errorMatch) {
				t.Fatalf("expected error containing %q, got %v", test.errorMatch, err)
			}
		})
	}
}

func TestDownloadSourceRejectsOversizedResponses(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 64)
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		errorMatch string
	}{
		{
			name: "content length",
			handler: func(response http.ResponseWriter, _ *http.Request) {
				response.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				_, _ = response.Write(payload)
			},
			errorMatch: "64 bytes, limit is 16",
		},
		{
			name: "streamed body",
			handler: func(response http.ResponseWriter, _ *http.Request) {
				response.(http.Flusher).Flush()
				_, _ = response.Write(payload)
			},
			errorMatch: "exceeds the 16-byte limit",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			defer server.Close()
			path, err := downloadSource(context.Background(), server.URL+"/part.parquet", 16, time.Second)
			if path != "" {
				t.Fatalf("oversized response left temporary file %q", path)
			}
			if err == nil || !strings.Contains(err.Error(), test.errorMatch) {
				t.Fatalf("expected error containing %q, got %v", test.errorMatch, err)
			}
		})
	}
}

func TestDownloadSourceRejectsHTTPError(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	if _, err := downloadSource(context.Background(), server.URL, 1024, time.Second); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("expected HTTP status error, got %v", err)
	}
}

func TestRunCLIHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runCLI(ctx, []string{
		"-source", writeTestParquet(t),
		"-articles", "1",
		"-min-chars", "0",
	}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func TestRunCLIFlagHandling(t *testing.T) {
	var help bytes.Buffer
	if err := runCLI(context.Background(), []string{"-help"}, &bytes.Buffer{}, &help); err != nil {
		t.Fatalf("show help: %v", err)
	}
	if !strings.Contains(help.String(), "Inspect Wikipedia preprocessing and chunking") || !strings.Contains(help.String(), "-source") {
		t.Fatalf("unexpected help output: %s", help.String())
	}
	if err := runCLI(context.Background(), []string{"-source", "sample.parquet", "extra"}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "unexpected positional arguments") {
		t.Fatalf("expected positional argument error, got %v", err)
	}
	if err := runCLI(context.Background(), []string{"-unknown"}, &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected unknown flag error")
	}
}

func TestOptionsValidate(t *testing.T) {
	valid := options{
		source:           "sample.parquet",
		articles:         1,
		chunkSize:        100,
		chunkOverlap:     10,
		parentSize:       200,
		maxDownloadBytes: 1024,
		requestTimeout:   time.Second,
	}
	tests := []struct {
		name       string
		mutate     func(*options)
		errorMatch string
	}{
		{name: "valid"},
		{name: "blank source", mutate: func(config *options) { config.source = "  " }, errorMatch: "-source"},
		{name: "negative skip", mutate: func(config *options) { config.skipRows = -1 }, errorMatch: "-skip-rows"},
		{name: "zero articles", mutate: func(config *options) { config.articles = 0 }, errorMatch: "-articles"},
		{name: "negative minimum", mutate: func(config *options) { config.minimumChars = -1 }, errorMatch: "-min-chars"},
		{name: "zero size", mutate: func(config *options) { config.chunkSize = 0 }, errorMatch: "-size"},
		{name: "negative overlap", mutate: func(config *options) { config.chunkOverlap = -1 }, errorMatch: "-overlap"},
		{name: "overlap equals size", mutate: func(config *options) { config.chunkOverlap = config.chunkSize }, errorMatch: "-overlap"},
		{name: "small parent", mutate: func(config *options) { config.parentSize = config.chunkSize - 1 }, errorMatch: "-parent-size"},
		{name: "negative preview", mutate: func(config *options) { config.preview = -1 }, errorMatch: "-preview"},
		{name: "zero download limit", mutate: func(config *options) { config.maxDownloadBytes = 0 }, errorMatch: "-max-download-bytes"},
		{name: "zero timeout", mutate: func(config *options) { config.requestTimeout = 0 }, errorMatch: "-request-timeout"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			if test.mutate != nil {
				test.mutate(&config)
			}
			err := config.validate()
			if test.errorMatch == "" {
				if err != nil {
					t.Fatalf("validate valid options: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.errorMatch) {
				t.Fatalf("expected error containing %q, got %v", test.errorMatch, err)
			}
		})
	}
}

func TestWikipediaDocumentFallbackIDAndEmptyContent(t *testing.T) {
	url := " https://zh.wikipedia.org/wiki/Fallback "
	title := " 回退条目 "
	content := " 正文 "
	document, ok := wikipediaDocument(wikipediaRow{URL: &url, Title: &title, Text: &content}, "part.parquet", "source", 7)
	if !ok {
		t.Fatal("non-empty row was rejected")
	}
	if document.ID != wikipediaDocumentID("", strings.TrimSpace(url), strings.TrimSpace(title)) || !strings.HasPrefix(document.ID, "wikipedia-zh-") || len(document.ID) != 45 {
		t.Fatalf("unexpected fallback document ID: %q", document.ID)
	}
	if document.Title != "回退条目" || document.Content != "正文" || document.Source.Path != "part.parquet#row=7" {
		t.Fatalf("unexpected fallback document: %#v", document)
	}
	if _, exists := document.Metadata["dataset_row_id"]; exists {
		t.Fatalf("fallback document unexpectedly has dataset_row_id: %#v", document.Metadata)
	}
	if _, ok := wikipediaDocument(wikipediaRow{}, "part.parquet", "source", 8); ok {
		t.Fatal("empty Wikipedia row was accepted")
	}
}

func TestReportHelpers(t *testing.T) {
	if got := metadataPath([]any{"历史", 2}); got != "历史 > 2" {
		t.Fatalf("metadataPath([]any) = %q", got)
	}
	if got := metadataPath("历史"); got != "" {
		t.Fatalf("metadataPath(string) = %q", got)
	}
	if got := previewText("  一  二 三  ", 2); got != "一 "+"..." {
		t.Fatalf("previewText() = %q", got)
	}
}

func writeTestParquet(t *testing.T) string {
	t.Helper()
	id := "42"
	articleURL := "https://zh.wikipedia.org/wiki/测试条目"
	title := "测试条目"
	text := strings.Join([]string{
		"测试条目",
		"测试条目是用于验证预处理器和分块器行为的百科条目。它包含足够的正文来产生多个子块。",
		"== 历史 ==",
		"这一章节介绍条目的历史背景。第一阶段形成基础能力，第二阶段增加结构信息，第三阶段验证重叠窗口。",
		"== 参考文献 ==",
		"参考资料一。参考资料二。",
	}, "\n\n")
	rows := []wikipediaRow{{ID: &id, URL: &articleURL, Title: &title, Text: &text}}
	return writeWikipediaRows(t, rows)
}

func writeWikipediaRows(t *testing.T, rows []wikipediaRow) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "train_part_000.parquet")
	if err := parquet.WriteFile(path, rows); err != nil {
		t.Fatalf("write parquet: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stat parquet: %v", err)
	}
	return path
}

func wikipediaTestRow(id, title, content string) wikipediaRow {
	return wikipediaRow{
		ID:    textPointer(id),
		URL:   textPointer("https://zh.wikipedia.org/wiki/" + id),
		Title: textPointer(title),
		Text:  textPointer(content),
	}
}

func textPointer(value string) *string {
	return &value
}
