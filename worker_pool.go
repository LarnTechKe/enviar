package enviar

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/LarnTechKe/work"
	"github.com/gomodule/redigo/redis"
)

// WorkerPool manages job handlers, middleware, and periodic schedules.
type WorkerPool interface {
	AddJobHandlers(handlers ...JobHandler)
	AddKnownJobNames(names ...string)
	AddRecurringJobs(cronTaskMap map[string]string)
	Start(ctx context.Context)
	Stop()
}

type workerPool struct {
	ctx  context.Context
	pool *work.WorkerPool
}

type workerPoolContext struct{}

// NewWorkerPool creates a pool with logging and panic-recovery middleware.
func NewWorkerPool(redisPool *redis.Pool, namespace string, concurrency uint) WorkerPool {
	pool := work.NewWorkerPool(workerPoolContext{}, concurrency, namespace, redisPool)
	pool.Middleware(logMiddleware)
	pool.Middleware(panicRecovery)
	return &workerPool{pool: pool}
}

// AddJobHandlers registers one or more job handlers with the pool.
func (wp *workerPool) AddJobHandlers(handlers ...JobHandler) {
	for _, h := range handlers {
		job := h.Job()

		opts := work.JobOptions{
			Priority: 1,
			MaxFails: 4,
		}
		for _, opt := range job.Options() {
			opt(&opts)
		}

		wrapped := wp.wrapJobHandler(h)
		wp.pool.JobWithOptions(job.Name(), opts, wrapped)
	}
}

// AddKnownJobNames registers job names that this pool does not handle but
// that may be enqueued with a delay (EnqueueBodyIn) from this process.
// Without this, the scheduler/requeuer Lua script will not recognise the
// job name when the delay expires and will send the job to the dead queue
// with "unknown job when requeueing".
//
// Unlike AddJobHandlers, these names are only added to the requeuer/scheduler
// so that delayed jobs are moved into their work queues on time. Workers in
// this pool will NOT fetch or process jobs from these queues.
func (wp *workerPool) AddKnownJobNames(names ...string) {
	wp.pool.AddKnownJobNames(names...)
}

// AddRecurringJobs registers cron-scheduled periodic jobs.
func (wp *workerPool) AddRecurringJobs(cronTaskMap map[string]string) {
	for spec, jobName := range cronTaskMap {
		wp.pool.PeriodicallyEnqueue(spec, jobName)
	}
}

// Start begins processing and blocks until SIGINT or SIGTERM is received.
func (wp *workerPool) Start(ctx context.Context) {
	wp.ctx = ctx
	wp.pool.Start()
	log.Printf("[enviar] worker pool started")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	log.Println("[enviar] shutting down...")
	wp.pool.Stop()
	log.Println("[enviar] stopped")
}

// Stop gracefully shuts down the pool.
func (wp *workerPool) Stop() {
	wp.pool.Stop()
}

// EmptyBody is what a handler receives when a job carries no payload.
const EmptyBody = "{}"

// jobBody returns the JSON payload a handler should receive for a job's args.
//
// Jobs enqueued through this package carry it as a JSON string under BodyKey.
// Jobs created elsewhere (a schedule or a one-off job from the web UI, another
// client) may not, and are still run rather than dropped:
//
//   - no arguments, or an empty body: the handler receives EmptyBody
//   - a body that is not a string: it is encoded as JSON
//   - arguments without a body: the arguments themselves are encoded as JSON
func jobBody(args map[string]interface{}) (string, error) {
	raw, hasBody := args[BodyKey]
	if !hasBody || raw == nil {
		rest := make(map[string]interface{}, len(args))
		for k, v := range args {
			if k != BodyKey {
				rest[k] = v
			}
		}
		if len(rest) == 0 {
			return EmptyBody, nil
		}
		data, err := json.Marshal(rest)
		if err != nil {
			return "", fmt.Errorf("encode job arguments: %w", err)
		}
		return string(data), nil
	}

	if body, ok := raw.(string); ok {
		if len(body) == 0 {
			return EmptyBody, nil
		}
		return body, nil
	}

	data, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("encode job body: %w", err)
	}
	return string(data), nil
}

// wrapJobHandler resolves the job's body and delegates to PerformJob. A job
// without a body still runs; see jobBody.
func (wp *workerPool) wrapJobHandler(handler JobHandler) func(job *work.Job) error {
	return func(job *work.Job) error {
		start := time.Now()

		jobCtx := wp.ctx
		if jobCtx == nil {
			jobCtx = context.Background()
		}

		body, err := jobBody(job.Args)
		if err != nil {
			log.Printf("[%s] id=%s FAILED: %v", job.Name, job.ID, err)
			return err
		}

		err = handler.PerformJob(jobCtx, body)
		dur := time.Since(start)

		if err != nil {
			log.Printf("[%s] id=%s FAILED in %s: %v", job.Name, job.ID, dur, err)
		} else {
			log.Printf("[%s] id=%s completed in %s", job.Name, job.ID, dur)
		}

		return err
	}
}

// --- middleware ---

func logMiddleware(job *work.Job, next work.NextMiddlewareFunc) error {
	log.Printf("[middleware] starting job_id=%s job_name=%s", job.ID, job.Name)
	return next()
}

// panicRecovery turns a panic in a handler into an error, so the job is
// retried and eventually dead-lettered like any other failed job instead of
// being recorded as a success.
func panicRecovery(job *work.Job, next work.NextMiddlewareFunc) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC] job_id=%s job_name=%s: %v\n%s",
				job.ID, job.Name, r, debug.Stack())
			fmt.Fprintf(os.Stderr, "[PANIC] recovered: %v\n", r)
			err = fmt.Errorf("panic in job %s: %v", job.Name, r)
		}
	}()
	return next()
}
