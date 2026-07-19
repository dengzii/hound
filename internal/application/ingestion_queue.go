package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/observability"
	"github.com/dengzii/hound/internal/ports"
)

const (
	defaultIngestionQueueCapacity = 32
	defaultIngestionWorkers       = 1
	defaultIngestionHistoryLimit  = 500
)

type ingestionJob struct {
	TaskID     string                      `json:"task_id"`
	Collection string                      `json:"collection"`
	Documents  []preparedIngestionDocument `json:"documents"`
}

type ingestionProgress struct {
	ProcessedDocuments int
	CreatedSummaries   int
	CreatedParents     int
	CreatedChunks      int
}

type ingestionProcessor func(context.Context, ingestionJob, func(ingestionProgress) error) error

type ingestionQueueOptions struct {
	Capacity     int
	Workers      int
	HistoryLimit int
	Processor    ingestionProcessor
	Store        ports.IngestionTaskStore
	Metrics      *observability.Registry
}

type ingestionQueue struct {
	jobs         chan ingestionJob
	workers      int
	historyLimit int
	processor    ingestionProcessor
	store        ports.IngestionTaskStore
	metrics      *observability.Registry
	ctx          context.Context
	cancel       context.CancelFunc

	mu        sync.RWMutex
	closed    bool
	tasks     map[string]*domain.IngestionTask
	taskOrder []string

	startOnce sync.Once
	closeOnce sync.Once
	waitGroup sync.WaitGroup
	done      chan struct{}
}

func newIngestionQueue(options ingestionQueueOptions) *ingestionQueue {
	if options.Capacity <= 0 {
		options.Capacity = defaultIngestionQueueCapacity
	}
	if options.Workers <= 0 {
		options.Workers = defaultIngestionWorkers
	}
	if options.HistoryLimit <= 0 {
		options.HistoryLimit = defaultIngestionHistoryLimit
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &ingestionQueue{
		jobs:         make(chan ingestionJob, options.Capacity),
		workers:      options.Workers,
		historyLimit: options.HistoryLimit,
		processor:    options.Processor,
		store:        options.Store,
		metrics:      options.Metrics,
		ctx:          ctx,
		cancel:       cancel,
		tasks:        make(map[string]*domain.IngestionTask),
		done:         make(chan struct{}),
	}
}

func (queue *ingestionQueue) Enqueue(ctx context.Context, job ingestionJob, documentTitles []string) (domain.IngestionTask, error) {
	taskID, err := newTaskID()
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("create ingestion task ID: %w", err)
	}
	documentIDs := make([]string, len(job.Documents))
	for index, document := range job.Documents {
		documentIDs[index] = document.ID
	}
	now := time.Now().UTC()
	task := &domain.IngestionTask{
		ID:             taskID,
		Status:         domain.IngestionTaskQueued,
		Collection:     job.Collection,
		DocumentCount:  len(job.Documents),
		DocumentIDs:    documentIDs,
		DocumentTitles: append([]string(nil), documentTitles...),
		CreatedAt:      now,
	}
	job.TaskID = taskID
	payload, err := json.Marshal(job)
	if err != nil {
		return domain.IngestionTask{}, fmt.Errorf("encode ingestion task payload: %w", err)
	}

	queue.mu.Lock()
	if queue.closed {
		queue.mu.Unlock()
		return domain.IngestionTask{}, fmt.Errorf("%w: ingestion queue is closed", domain.ErrUnavailable)
	}
	if len(queue.jobs) >= cap(queue.jobs) {
		queue.mu.Unlock()
		return domain.IngestionTask{}, fmt.Errorf("%w: ingestion queue capacity reached", domain.ErrQueueFull)
	}
	if queue.store != nil {
		if err := queue.store.Create(ctx, *task, payload); err != nil {
			queue.mu.Unlock()
			return domain.IngestionTask{}, err
		}
	}
	queue.tasks[taskID] = task
	queue.taskOrder = append(queue.taskOrder, taskID)
	select {
	case queue.jobs <- job:
		result := cloneIngestionTask(*task)
		queue.mu.Unlock()
		queue.startWorkers()
		return result, nil
	default:
		if queue.store != nil {
			_ = queue.store.Delete(context.Background(), taskID)
		}
		delete(queue.tasks, taskID)
		queue.taskOrder = queue.taskOrder[:len(queue.taskOrder)-1]
		queue.mu.Unlock()
		return domain.IngestionTask{}, fmt.Errorf("%w: ingestion queue capacity reached", domain.ErrQueueFull)
	}
}

func (queue *ingestionQueue) Recover(ctx context.Context) (int, error) {
	if queue.store == nil {
		return 0, nil
	}
	recoverable, err := queue.store.ListIncomplete(ctx)
	if err != nil {
		return 0, err
	}
	jobs := make([]ingestionJob, 0, len(recoverable))
	queue.mu.Lock()
	if queue.closed {
		queue.mu.Unlock()
		return 0, fmt.Errorf("%w: ingestion queue is closed", domain.ErrUnavailable)
	}
	for _, stored := range recoverable {
		var job ingestionJob
		if len(stored.Payload) == 0 {
			if err := queue.failRecovery(ctx, stored.Task, "persisted payload is empty"); err != nil {
				queue.mu.Unlock()
				return 0, err
			}
			continue
		}
		if err := json.Unmarshal(stored.Payload, &job); err != nil {
			if updateErr := queue.failRecovery(ctx, stored.Task, "decode persisted payload: "+err.Error()); updateErr != nil {
				queue.mu.Unlock()
				return 0, updateErr
			}
			continue
		}
		if job.TaskID != stored.Task.ID || strings.TrimSpace(job.Collection) == "" || job.Collection != stored.Task.Collection || len(job.Documents) == 0 {
			if err := queue.failRecovery(ctx, stored.Task, "persisted payload is inconsistent"); err != nil {
				queue.mu.Unlock()
				return 0, err
			}
			continue
		}
		task := cloneIngestionTask(stored.Task)
		task.Status = domain.IngestionTaskQueued
		task.ProcessedDocuments = 0
		task.CreatedSummaries = 0
		task.CreatedParents = 0
		task.CreatedChunks = 0
		task.Error = ""
		task.StartedAt = nil
		task.FinishedAt = nil
		if err := queue.store.Update(ctx, task); err != nil {
			queue.mu.Unlock()
			return 0, fmt.Errorf("reset recovered ingestion task %q: %w", task.ID, err)
		}
		queue.tasks[task.ID] = &task
		queue.taskOrder = append(queue.taskOrder, task.ID)
		jobs = append(jobs, job)
	}
	queue.mu.Unlock()
	if len(jobs) == 0 {
		return 0, nil
	}
	queue.startWorkers()
	queue.metrics.AddRecoveredTasks(len(jobs))
	queue.waitGroup.Add(1)
	go func() {
		defer queue.waitGroup.Done()
		for _, job := range jobs {
			select {
			case queue.jobs <- job:
			case <-queue.ctx.Done():
				return
			}
		}
	}()
	return len(jobs), nil
}

func (queue *ingestionQueue) failRecovery(ctx context.Context, task domain.IngestionTask, reason string) error {
	now := time.Now().UTC()
	task.Status = domain.IngestionTaskFailed
	task.Error = "task cannot be recovered: " + reason
	task.FinishedAt = &now
	if err := queue.store.Update(ctx, task); err != nil {
		return fmt.Errorf("mark ingestion task %q as unrecoverable: %w", task.ID, err)
	}
	queue.metrics.RecordIngestion("recovery_failed", 0)
	return nil
}

func (queue *ingestionQueue) List(ctx context.Context, status domain.IngestionTaskStatus, limit int) ([]domain.IngestionTask, int, error) {
	if queue.store != nil {
		tasks, total, err := queue.store.List(ctx, ports.IngestionTaskListQuery{Status: status, Limit: limit})
		return tasks, total, err
	}
	queue.mu.RLock()
	defer queue.mu.RUnlock()
	tasks := make([]domain.IngestionTask, 0, min(limit, len(queue.taskOrder)))
	total := 0
	for index := len(queue.taskOrder) - 1; index >= 0; index-- {
		task := queue.tasks[queue.taskOrder[index]]
		if status != "" && task.Status != status {
			continue
		}
		total++
		if len(tasks) < limit {
			tasks = append(tasks, cloneIngestionTask(*task))
		}
	}
	return tasks, total, nil
}

func (queue *ingestionQueue) Status(ctx context.Context) (IngestionQueueStatus, error) {
	queue.mu.RLock()
	status := IngestionQueueStatus{
		State:    "idle",
		Capacity: cap(queue.jobs),
		Workers:  queue.workers,
	}
	closed := queue.closed
	if queue.store == nil {
		for _, task := range queue.tasks {
			switch task.Status {
			case domain.IngestionTaskQueued:
				status.Queued++
			case domain.IngestionTaskRunning:
				status.Running++
			case domain.IngestionTaskCompleted:
				status.Completed++
			case domain.IngestionTaskFailed:
				status.Failed++
			}
		}
	}
	queue.mu.RUnlock()
	if queue.store != nil {
		counts, err := queue.store.Counts(ctx)
		if err != nil {
			return IngestionQueueStatus{}, err
		}
		status.Queued = counts.Queued
		status.Running = counts.Running
		status.Completed = counts.Completed
		status.Failed = counts.Failed
	}
	switch {
	case closed:
		status.State = "closed"
	case status.Running > 0:
		status.State = "processing"
	case status.Queued > 0:
		status.State = "waiting"
	}
	return status, nil
}

func (queue *ingestionQueue) Close(ctx context.Context) error {
	queue.closeOnce.Do(func() {
		queue.mu.Lock()
		queue.closed = true
		queue.mu.Unlock()
		queue.cancel()
		go func() {
			queue.waitGroup.Wait()
			close(queue.done)
		}()
	})

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-queue.done:
		return nil
	}
}

func (queue *ingestionQueue) startWorkers() {
	queue.startOnce.Do(func() {
		queue.waitGroup.Add(queue.workers)
		for range queue.workers {
			go queue.runWorker()
		}
	})
}

func (queue *ingestionQueue) runWorker() {
	defer queue.waitGroup.Done()
	for {
		select {
		case <-queue.ctx.Done():
			return
		case job := <-queue.jobs:
			if queue.ctx.Err() != nil {
				return
			}
			if !queue.startTask(job.TaskID) {
				continue
			}
			startedAt := time.Now()
			err := queue.processor(queue.ctx, job, func(progress ingestionProgress) error {
				return queue.reportProgress(job.TaskID, progress)
			})
			outcome := "completed"
			if err != nil {
				outcome = "failed"
				if errors.Is(err, context.Canceled) && queue.ctx.Err() != nil {
					outcome = "interrupted"
				}
			}
			queue.metrics.RecordIngestion(outcome, time.Since(startedAt))
			queue.finishTask(job.TaskID, err)
		}
	}
}

func (queue *ingestionQueue) startTask(taskID string) bool {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	task := queue.tasks[taskID]
	if task == nil || task.Status != domain.IngestionTaskQueued {
		return false
	}
	now := time.Now().UTC()
	task.Status = domain.IngestionTaskRunning
	task.StartedAt = &now
	if queue.store != nil {
		if err := queue.store.Update(queue.ctx, cloneIngestionTask(*task)); err != nil {
			task.Status = domain.IngestionTaskFailed
			task.Error = fmt.Sprintf("persist task state: %v", err)
			task.FinishedAt = &now
			return false
		}
	}
	return true
}

func (queue *ingestionQueue) reportProgress(taskID string, progress ingestionProgress) error {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	task := queue.tasks[taskID]
	if task == nil || task.Status != domain.IngestionTaskRunning {
		return nil
	}
	task.ProcessedDocuments += progress.ProcessedDocuments
	task.CreatedSummaries += progress.CreatedSummaries
	task.CreatedParents += progress.CreatedParents
	task.CreatedChunks += progress.CreatedChunks
	if queue.store != nil {
		return queue.store.Update(queue.ctx, cloneIngestionTask(*task))
	}
	return nil
}

func (queue *ingestionQueue) finishTask(taskID string, taskError error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	task := queue.tasks[taskID]
	if task == nil || task.Status != domain.IngestionTaskRunning {
		return
	}
	now := time.Now().UTC()
	if taskError != nil && errors.Is(taskError, context.Canceled) && queue.closed {
		task.Status = domain.IngestionTaskQueued
		task.ProcessedDocuments = 0
		task.CreatedSummaries = 0
		task.CreatedParents = 0
		task.CreatedChunks = 0
		task.Error = ""
		task.StartedAt = nil
		task.FinishedAt = nil
		if queue.store != nil {
			_ = queue.store.Update(context.Background(), cloneIngestionTask(*task))
		}
		return
	}
	task.FinishedAt = &now
	if taskError == nil {
		task.Status = domain.IngestionTaskCompleted
	} else {
		task.Status = domain.IngestionTaskFailed
		task.Error = taskError.Error()
	}
	if queue.store != nil {
		_ = queue.store.Update(queue.ctx, cloneIngestionTask(*task))
		_ = queue.store.Trim(queue.ctx, queue.historyLimit)
	}
	queue.trimHistoryLocked()
}

func (queue *ingestionQueue) trimHistoryLocked() {
	for len(queue.taskOrder) > queue.historyLimit {
		taskID := queue.taskOrder[0]
		status := queue.tasks[taskID].Status
		if status != domain.IngestionTaskCompleted && status != domain.IngestionTaskFailed {
			return
		}
		delete(queue.tasks, taskID)
		queue.taskOrder = queue.taskOrder[1:]
	}
}

func cloneIngestionTask(task domain.IngestionTask) domain.IngestionTask {
	task.DocumentIDs = append([]string(nil), task.DocumentIDs...)
	task.DocumentTitles = append([]string(nil), task.DocumentTitles...)
	if task.StartedAt != nil {
		startedAt := *task.StartedAt
		task.StartedAt = &startedAt
	}
	if task.FinishedAt != nil {
		finishedAt := *task.FinishedAt
		task.FinishedAt = &finishedAt
	}
	return task
}

func newTaskID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value[:])
	return "task-" + encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}
