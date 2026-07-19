package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dengzii/hound/internal/domain"
)

type batchJob struct {
	Number         int
	Documents      []domain.Document
	Bytes          int64
	RowsReadCursor int64
}

type batchDispatcher struct {
	importer *importer
	ctx      context.Context
	cancel   context.CancelFunc
	jobs     chan batchJob

	waitGroup sync.WaitGroup
	closeOnce sync.Once
	errorMu   sync.Mutex
	err       error

	progressMu         sync.Mutex
	startedAt          time.Time
	totalDocuments     int
	completedDocuments int
	completedBatches   int
	initialDocuments   int
}

func newBatchDispatcher(ctx context.Context, importer *importer, concurrency, initialDocuments int) *batchDispatcher {
	dispatcherContext, cancel := context.WithCancel(ctx)
	dispatcher := &batchDispatcher{
		importer:         importer,
		ctx:              dispatcherContext,
		cancel:           cancel,
		jobs:             make(chan batchJob, concurrency),
		startedAt:        time.Now(),
		totalDocuments:   importer.config.MaxDocuments,
		initialDocuments: initialDocuments,
	}
	dispatcher.waitGroup.Add(concurrency)
	for worker := 0; worker < concurrency; worker++ {
		go dispatcher.runWorker()
	}
	return dispatcher
}

func (dispatcher *batchDispatcher) Dispatch(ctx context.Context, job batchJob) error {
	if err := dispatcher.Error(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-dispatcher.ctx.Done():
		if err := dispatcher.Error(); err != nil {
			return err
		}
		return dispatcher.ctx.Err()
	case dispatcher.jobs <- job:
		return nil
	}
}

func (dispatcher *batchDispatcher) Cancel() {
	dispatcher.cancel()
}

func (dispatcher *batchDispatcher) Close() error {
	dispatcher.closeOnce.Do(func() {
		close(dispatcher.jobs)
		dispatcher.waitGroup.Wait()
		dispatcher.cancel()
	})
	return dispatcher.Error()
}

func (dispatcher *batchDispatcher) Error() error {
	dispatcher.errorMu.Lock()
	defer dispatcher.errorMu.Unlock()
	return dispatcher.err
}

func (dispatcher *batchDispatcher) runWorker() {
	defer dispatcher.waitGroup.Done()
	for {
		select {
		case <-dispatcher.ctx.Done():
			return
		case job, open := <-dispatcher.jobs:
			if !open {
				return
			}
			if err := dispatcher.process(job); err != nil {
				dispatcher.setError(err)
				return
			}
		}
	}
}

func (dispatcher *batchDispatcher) process(job batchJob) error {
	for attempt := 1; attempt <= dispatcher.importer.config.MaxAttempts; attempt++ {
		err := dispatcher.processAttempt(job, attempt)
		if err == nil {
			if err := dispatcher.recordProgress(job); err != nil {
				return err
			}
			return nil
		}
		var inProgress *taskInProgressError
		if errors.As(err, &inProgress) {
			return err
		}
		if attempt == dispatcher.importer.config.MaxAttempts {
			return err
		}
		delay := time.Duration(attempt) * dispatcher.importer.config.RetryBackoff
		dispatcher.importer.logf("retrying batch=%d next_attempt=%d delay=%s error=%v\n", job.Number, attempt+1, delay, err)
		timer := time.NewTimer(delay)
		select {
		case <-dispatcher.ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return dispatcher.ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

func (dispatcher *batchDispatcher) processAttempt(job batchJob, attempt int) error {
	task, err := dispatcher.importer.submitBatch(dispatcher.ctx, job.Documents)
	if err != nil {
		return fmt.Errorf("submit batch %d attempt %d: %w", job.Number, attempt, err)
	}
	dispatcher.importer.logf("submitted batch=%d attempt=%d task=%s documents=%d bytes=%d\n", job.Number, attempt, task.ID, len(job.Documents), job.Bytes)
	if !dispatcher.importer.config.WaitForTasks {
		return nil
	}
	if err := dispatcher.importer.waitForTask(dispatcher.ctx, task.ID); err != nil {
		return fmt.Errorf("wait for batch %d attempt %d: %w", job.Number, attempt, err)
	}
	dispatcher.importer.logf("completed batch=%d attempt=%d task=%s\n", job.Number, attempt, task.ID)
	return nil
}

func (dispatcher *batchDispatcher) recordProgress(job batchJob) error {
	dispatcher.progressMu.Lock()
	defer dispatcher.progressMu.Unlock()
	checkpoint, err := dispatcher.importer.checkpoint.CompleteBatch(job.Number, job.RowsReadCursor, len(job.Documents))
	if err != nil {
		return err
	}
	dispatcher.completedDocuments += len(job.Documents)
	dispatcher.completedBatches++
	elapsed := time.Since(dispatcher.startedAt)
	rate := float64(dispatcher.completedDocuments) / elapsed.Seconds()
	cumulativeDocuments := dispatcher.initialDocuments + dispatcher.completedDocuments
	if dispatcher.importer.checkpoint != nil {
		cumulativeDocuments = int(checkpoint.CompletedDocuments)
	}
	remaining := max(dispatcher.totalDocuments-cumulativeDocuments, 0)
	eta := time.Duration(0)
	if rate > 0 {
		eta = time.Duration(float64(remaining) / rate * float64(time.Second)).Round(time.Second)
	}
	dispatcher.importer.logf("progress documents=%d/%d run_documents=%d batches=%d rate=%.2f docs/s elapsed=%s eta=%s checkpoint_rows=%d\n",
		cumulativeDocuments, dispatcher.totalDocuments, dispatcher.completedDocuments, dispatcher.completedBatches, rate, elapsed.Round(time.Second), eta, checkpoint.NextSkipRows)
	return nil
}

func (dispatcher *batchDispatcher) setError(err error) {
	if err == nil {
		return
	}
	dispatcher.errorMu.Lock()
	if dispatcher.err == nil {
		dispatcher.err = err
	} else {
		dispatcher.err = errors.Join(dispatcher.err, err)
	}
	dispatcher.errorMu.Unlock()
	dispatcher.cancel()
}
