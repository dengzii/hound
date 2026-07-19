package domain

type EmbeddingPurpose string

const (
	EmbeddingPurposeDocument EmbeddingPurpose = "document"
	EmbeddingPurposeQuery    EmbeddingPurpose = "query"
)

type Embedding struct {
	Index  int       `json:"index"`
	Vector []float32 `json:"vector"`
}

type RerankDocument struct {
	ID       string         `json:"id"`
	Content  string         `json:"content"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type RankedDocument struct {
	Index    int            `json:"index"`
	Score    float64        `json:"score"`
	Document RerankDocument `json:"document"`
}
