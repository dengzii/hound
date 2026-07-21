package domain

type SearchMode string

const (
	SearchModeVector SearchMode = "vector"
	SearchModeHybrid SearchMode = "hybrid"
)

type Filter map[string]any

type SearchHit struct {
	ID             string           `json:"id"`
	DocumentID     string           `json:"document_id,omitempty"`
	ChunkID        string           `json:"chunk_id,omitempty"`
	ParentID       string           `json:"parent_id,omitempty"`
	Score          float64          `json:"score"`
	Content        string           `json:"content,omitempty"`
	URI            string           `json:"uri,omitempty"`
	Metadata       map[string]any   `json:"metadata,omitempty"`
	Evidence       []SearchEvidence `json:"evidence,omitempty"`
	RecordKind     string           `json:"-"`
	ParentContent  string           `json:"-"`
	ParentMetadata map[string]any   `json:"-"`
}

type SearchEvidence struct {
	ID       string         `json:"id"`
	ChunkID  string         `json:"chunk_id"`
	Score    float64        `json:"score"`
	Content  string         `json:"content"`
	Start    int            `json:"start"`
	End      int            `json:"end"`
	Metadata map[string]any `json:"metadata,omitempty"`
}
