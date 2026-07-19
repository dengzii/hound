package ports

import "context"

// SummaryRequest contains bounded, human-readable context for one summary.
// The application owns truncation and persistence metadata; providers only
// generate the summary text.
type SummaryRequest struct {
	Title    string
	Section  string
	Content  string
	MaxChars int
	Scope    string
}

type Summarizer interface {
	Summarize(context.Context, SummaryRequest) (string, error)
	Model() string
}
