package application

import (
	"context"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestEmbedPassesInstructionToProvider(t *testing.T) {
	embedder := &embeddingOptionsCapture{}
	service := NewService(Dependencies{Embedder: embedder})
	defer closeIngestionTestService(t, service)

	result, err := service.Embed(context.Background(), EmbeddingRequest{
		Inputs:      []string{"query"},
		Purpose:     domain.EmbeddingPurposeQuery,
		Instruction: " retrieve relevant passages ",
	})
	if err != nil {
		t.Fatalf("embed instructed query: %v", err)
	}
	if result.Dimensions != 2 || embedder.options.Purpose != domain.EmbeddingPurposeQuery || embedder.options.Instruction != "retrieve relevant passages" {
		t.Fatalf("unexpected embedding result or options: result=%#v options=%#v", result, embedder.options)
	}
}

type embeddingOptionsCapture struct {
	options ports.EmbedOptions
}

func (embedder *embeddingOptionsCapture) Embed(_ context.Context, inputs []string, options ports.EmbedOptions) ([]domain.Embedding, error) {
	embedder.options = options
	result := make([]domain.Embedding, len(inputs))
	for index := range inputs {
		result[index] = domain.Embedding{Index: index, Vector: []float32{0.1, 0.2}}
	}
	return result, nil
}

func (*embeddingOptionsCapture) Model() string { return "embed-model" }

func (*embeddingOptionsCapture) Dimensions() int { return 2 }
