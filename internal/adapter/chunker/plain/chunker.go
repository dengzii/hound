package plain

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type Config struct {
	DefaultSize       int
	DefaultOverlap    int
	DefaultParentSize int
}

type Chunker struct {
	config Config
}

var _ ports.Chunker = (*Chunker)(nil)

func New(config Config) *Chunker {
	return &Chunker{config: config}
}

func (chunker *Chunker) Chunk(ctx context.Context, preprocessed domain.PreprocessedDocument, options domain.ChunkingOptions) ([]domain.Chunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(preprocessed.Sections) == 0 {
		return nil, fmt.Errorf("%w: preprocessed document must contain at least one section", domain.ErrInvalidArgument)
	}
	size, overlap, parentSize, err := chunker.resolveOptions(options)
	if err != nil {
		return nil, err
	}

	chunks := make([]domain.Chunk, 0, len(preprocessed.Sections))
	baseOffset := 0
	parentPosition := 0
	for _, section := range preprocessed.Sections {
		sectionChunks, hasNonWhitespace, err := chunkSection(ctx, preprocessed.Document, section, baseOffset, size, overlap)
		if err != nil {
			return nil, err
		}
		if !hasNonWhitespace {
			baseOffset += len([]rune(section.Content)) + 2
			continue
		}
		assignParents(sectionChunks, preprocessed.Document, parentSize, parentPosition)
		parentPosition += countParents(sectionChunks)
		for index := range sectionChunks {
			sectionChunks[index].Position = len(chunks) + index
		}
		chunks = append(chunks, sectionChunks...)
		baseOffset += len([]rune(section.Content)) + 2
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("%w: preprocessed document contains no chunkable text", domain.ErrInvalidArgument)
	}
	return chunks, nil
}

func chunkSection(ctx context.Context, document domain.Document, section domain.PreprocessedSection, baseOffset, size, overlap int) ([]domain.Chunk, bool, error) {
	if !utf8.ValidString(section.Content) {
		return nil, false, fmt.Errorf("%w: preprocessed content must be valid UTF-8", domain.ErrInvalidArgument)
	}
	runes := []rune(section.Content)
	step := size - overlap
	chunks := make([]domain.Chunk, 0, 1+len(runes)/step)
	hasNonWhitespace := false
	for _, value := range runes {
		if !unicode.IsSpace(value) {
			hasNonWhitespace = true
			break
		}
	}
	if !hasNonWhitespace {
		return nil, false, nil
	}
	metadata := maps.Clone(document.Metadata)
	if metadata == nil {
		metadata = make(map[string]any, len(section.Metadata))
	}
	for key, value := range section.Metadata {
		metadata[key] = value
	}
	metadata["chunking_strategy"] = "plain"

	for start := 0; start < len(runes); start += step {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		end := min(start+size, len(runes))
		chunks = append(chunks, domain.Chunk{
			DocumentID: document.ID,
			Content:    string(runes[start:end]),
			Start:      baseOffset + start,
			End:        baseOffset + end,
			Metadata:   maps.Clone(metadata),
		})
		if end == len(runes) {
			break
		}
	}
	return chunks, true, nil
}

func (chunker *Chunker) resolveOptions(options domain.ChunkingOptions) (int, int, int, error) {
	strategy := strings.TrimSpace(options.Strategy)
	if strategy != "" && strategy != "plain" && strategy != "auto" {
		return 0, 0, 0, fmt.Errorf("%w: unsupported plain chunking strategy %q", domain.ErrInvalidArgument, options.Strategy)
	}

	size := chunker.config.DefaultSize
	overlap := chunker.config.DefaultOverlap
	if options.Size != 0 {
		size = options.Size
		overlap = options.Overlap
	} else if options.Overlap != 0 {
		overlap = options.Overlap
	}
	if size <= 0 {
		return 0, 0, 0, fmt.Errorf("%w: chunk size must be greater than zero", domain.ErrInvalidArgument)
	}
	if overlap < 0 {
		return 0, 0, 0, fmt.Errorf("%w: chunk overlap must not be negative", domain.ErrInvalidArgument)
	}
	if overlap >= size {
		return 0, 0, 0, fmt.Errorf("%w: chunk overlap must be smaller than chunk size", domain.ErrInvalidArgument)
	}
	parentSize := options.ParentSize
	if parentSize == 0 {
		parentSize = chunker.config.DefaultParentSize
	}
	if parentSize == 0 {
		parentSize = size
		if size <= int(^uint(0)>>1)/3 {
			parentSize = size * 3
		}
	}
	if parentSize < size {
		return 0, 0, 0, fmt.Errorf("%w: parent chunk size must be greater than or equal to child chunk size", domain.ErrInvalidArgument)
	}
	return size, overlap, parentSize, nil
}

func assignParents(chunks []domain.Chunk, document domain.Document, parentSize, positionOffset int) {
	for first, position := 0, positionOffset; first < len(chunks); position++ {
		last := first + 1
		start := chunks[first].Start
		end := chunks[first].End
		for last < len(chunks) && chunks[last].End-start <= parentSize {
			end = chunks[last].End
			last++
		}
		parent := &domain.ParentChunk{
			DocumentID: document.ID,
			Content:    joinedChunkContent(chunks[first:last]),
			Position:   position,
			Start:      start,
			End:        end,
			Metadata:   maps.Clone(chunks[first].Metadata),
		}
		for index := first; index < last; index++ {
			chunks[index].Parent = parent
		}
		first = last
	}
}

func countParents(chunks []domain.Chunk) int {
	parents := make(map[*domain.ParentChunk]struct{})
	for _, chunk := range chunks {
		if chunk.Parent != nil {
			parents[chunk.Parent] = struct{}{}
		}
	}
	return len(parents)
}

func joinedChunkContent(chunks []domain.Chunk) string {
	if len(chunks) == 0 {
		return ""
	}
	content := append([]rune(nil), []rune(chunks[0].Content)...)
	end := chunks[0].End
	for _, chunk := range chunks[1:] {
		value := []rune(chunk.Content)
		overlap := max(end-chunk.Start, 0)
		if overlap < len(value) {
			content = append(content, value[overlap:]...)
		}
		end = max(end, chunk.End)
	}
	return string(content)
}
