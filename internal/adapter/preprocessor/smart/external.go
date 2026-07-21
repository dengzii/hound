package smart

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
)

const externalCommandStderrLimit int64 = 64 << 10

type cappedBuffer struct {
	buffer   bytes.Buffer
	limit    int64
	overflow bool
}

func (buffer *cappedBuffer) Write(value []byte) (int, error) {
	written := len(value)
	remaining := buffer.limit - int64(buffer.buffer.Len())
	if remaining <= 0 {
		buffer.overflow = true
		return written, nil
	}
	if int64(len(value)) > remaining {
		value = value[:remaining]
		buffer.overflow = true
	}
	_, _ = buffer.buffer.Write(value)
	return written, nil
}

func (buffer *cappedBuffer) String() string {
	return buffer.buffer.String()
}

func (preprocessor *Preprocessor) runExternalTextCommand(
	ctx context.Context,
	command []string,
	source io.ReaderAt,
	contentSize int64,
	extension string,
) (string, error) {
	if len(command) == 0 {
		return "", fmt.Errorf("external text command is not configured")
	}
	hasInput := false
	for _, token := range command {
		if strings.TrimSpace(token) == "" {
			return "", fmt.Errorf("external text command contains an empty token")
		}
		if strings.Contains(token, "{input}") {
			hasInput = true
		}
	}
	if !hasInput {
		return "", fmt.Errorf("external text command must contain an {input} token")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	temporary, err := os.CreateTemp("", "hound-preprocess-*"+extension)
	if err != nil {
		return "", fmt.Errorf("create temporary input: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := io.Copy(temporary, io.NewSectionReader(source, 0, contentSize)); err != nil {
		_ = temporary.Close()
		return "", fmt.Errorf("write temporary input: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return "", fmt.Errorf("close temporary input: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	arguments := make([]string, len(command))
	for index, token := range command {
		arguments[index] = strings.ReplaceAll(token, "{input}", temporaryPath)
	}
	process := exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	stdout := &cappedBuffer{limit: preprocessor.maxExtractedBytes()}
	stderr := &cappedBuffer{limit: externalCommandStderrLimit}
	process.Stdout = stdout
	process.Stderr = stderr
	if err := process.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("external text command failed: %w: %s", err, detail)
		}
		return "", fmt.Errorf("external text command failed: %w", err)
	}
	if stdout.overflow {
		return "", fmt.Errorf("external text exceeds the %d-byte extraction limit", preprocessor.maxExtractedBytes())
	}
	result := stdout.String()
	if !utf8.ValidString(result) {
		return "", fmt.Errorf("external text command output must be valid UTF-8")
	}
	if strings.TrimSpace(result) == "" {
		return "", fmt.Errorf("external text command produced no text")
	}
	return result, nil
}

func externalTextSections(content string, documentType string, extractor string) []domain.PreprocessedSection {
	pages := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\f")
	sections := make([]domain.PreprocessedSection, 0, len(pages))
	for index, page := range pages {
		page = normalizePDFText(page)
		if page == "" {
			continue
		}
		metadata := map[string]any{
			"document_type":  documentType,
			"text_extractor": extractor,
		}
		if documentType == "pdf" {
			metadata["page"] = index + 1
			metadata["page_count"] = len(pages)
		}
		sections = append(sections, domain.PreprocessedSection{Content: page, Metadata: metadata})
	}
	return sections
}
