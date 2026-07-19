package ports

import (
	"context"
	"io"

	"github.com/dengzii/hound/internal/domain"
)

type IngestionTaskListQuery struct {
	Status domain.IngestionTaskStatus
	Limit  int
}

type IngestionTaskCounts struct {
	Queued    int
	Running   int
	Completed int
	Failed    int
}

type RecoverableIngestionTask struct {
	Task    domain.IngestionTask
	Payload []byte
}

type IngestionTaskStore interface {
	io.Closer
	Create(context.Context, domain.IngestionTask, []byte) error
	Update(context.Context, domain.IngestionTask) error
	Delete(context.Context, string) error
	List(context.Context, IngestionTaskListQuery) ([]domain.IngestionTask, int, error)
	ListIncomplete(context.Context) ([]RecoverableIngestionTask, error)
	Counts(context.Context) (IngestionTaskCounts, error)
	Trim(context.Context, int) error
}
