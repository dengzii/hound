package ports

import (
	"context"

	"github.com/dengzii/hound/internal/domain"
)

type QueryUnderstandingOptions struct {
	MaxSubQueries int
}

type QueryUnderstander interface {
	Understand(context.Context, string, QueryUnderstandingOptions) (domain.QueryUnderstanding, error)
}
