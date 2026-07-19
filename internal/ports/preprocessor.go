package ports

import (
	"context"
	"io"

	"github.com/dengzii/hound/internal/domain"
)

type Preprocessor interface {
	Preprocess(context.Context, domain.Document, domain.PreprocessingOptions) (domain.PreprocessedDocument, error)
	PreprocessReader(context.Context, domain.Document, io.ReaderAt, int64, domain.PreprocessingOptions) (domain.PreprocessedDocument, error)
}
