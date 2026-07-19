package domain

type QueryTrack string

const (
	QueryTrackMemory    QueryTrack = "memory"
	QueryTrackKnowledge QueryTrack = "knowledge"
	QueryTrackMixed     QueryTrack = "mixed"
)

type QuerySubQuery struct {
	Query       string     `json:"query"`
	TargetTrack QueryTrack `json:"target_track"`
}

type QueryUnderstanding struct {
	PrimaryIntent   QueryTrack      `json:"primary_intent"`
	Confidence      float64         `json:"confidence"`
	RetrievalIntent RetrievalIntent `json:"retrieval_intent,omitempty"`
	MetadataFilters Filter          `json:"metadata_filters,omitempty"`
	SubQueries      []QuerySubQuery `json:"sub_queries"`
	ExpandedTerms   []string        `json:"expanded_terms"`
	Source          string          `json:"source"`
}
