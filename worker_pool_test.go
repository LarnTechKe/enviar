package enviar

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LarnTechKe/work"
)

// --- test helpers ---

type testJob struct {
	name string
	opts []JobOption
}

func (j testJob) Name() string         { return j.name }
func (j testJob) Options() []JobOption { return j.opts }

type testHandler struct {
	job      Job
	called   bool
	lastCtx  context.Context
	lastBody string
	err      error
}

func (h *testHandler) Job() Job { return h.job }

func (h *testHandler) PerformJob(ctx context.Context, body string) error {
	h.called = true
	h.lastCtx = ctx
	h.lastBody = body
	return h.err
}

// --- tests ---

func TestWrapJobHandler_CallsPerformJob(t *testing.T) {
	handler := &testHandler{
		job: testJob{name: "test_job", opts: nil},
	}

	wp := &workerPool{}
	wrapped := wp.wrapJobHandler(handler)

	job := &work.Job{
		Name: "test_job",
		ID:   "abc-123",
		Args: map[string]interface{}{
			BodyKey: `{"email":"test@example.com"}`,
		},
	}

	err := wrapped(job)
	if err != nil {
		t.Fatalf("wrapped() returned error: %v", err)
	}
	if !handler.called {
		t.Fatal("handler.PerformJob was not called")
	}
	if handler.lastBody != `{"email":"test@example.com"}` {
		t.Errorf("body = %q, want JSON string", handler.lastBody)
	}
}

// A job without a usable body string still runs. Schedules and one-off jobs
// created in the web UI often carry no payload at all.
func TestWrapJobHandler_BodyResolution(t *testing.T) {
	cases := []struct {
		name string
		args map[string]interface{}
		want string
	}{
		{"nil args", nil, EmptyBody},
		{"no arguments", map[string]interface{}{}, EmptyBody},
		{"nil body", map[string]interface{}{BodyKey: nil}, EmptyBody},
		{"empty body", map[string]interface{}{BodyKey: ""}, EmptyBody},
		{"object body", map[string]interface{}{BodyKey: map[string]interface{}{"days": 30}}, `{"days":30}`},
		{"number body", map[string]interface{}{BodyKey: 12345}, `12345`},
		{"arguments without a body", map[string]interface{}{"days": 30, "dry_run": true}, `{"days":30,"dry_run":true}`},
		{"string body wins over other arguments", map[string]interface{}{BodyKey: `{"a":1}`, "x": 1}, `{"a":1}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := &testHandler{job: testJob{name: "test_job"}}
			wrapped := (&workerPool{}).wrapJobHandler(handler)

			if err := wrapped(&work.Job{Name: "test_job", ID: "abc", Args: tc.args}); err != nil {
				t.Fatalf("wrapped() returned error: %v", err)
			}
			if !handler.called {
				t.Fatal("handler.PerformJob was not called")
			}
			if handler.lastBody != tc.want {
				t.Errorf("body = %q, want %q", handler.lastBody, tc.want)
			}
		})
	}
}

func TestWrapJobHandler_UnencodableBodyFails(t *testing.T) {
	handler := &testHandler{job: testJob{name: "test_job"}}
	wrapped := (&workerPool{}).wrapJobHandler(handler)

	err := wrapped(&work.Job{Name: "test_job", ID: "abc", Args: map[string]interface{}{BodyKey: make(chan int)}})
	if err == nil {
		t.Fatal("expected an error for a body that cannot be encoded")
	}
	if handler.called {
		t.Error("handler should not run when the body cannot be encoded")
	}
}

func TestWrapJobHandler_ReturnsHandlerError(t *testing.T) {
	expectedErr := errors.New("processing failed")
	handler := &testHandler{
		job: testJob{name: "fail_job"},
		err: expectedErr,
	}

	wp := &workerPool{}
	wrapped := wp.wrapJobHandler(handler)

	job := &work.Job{
		Name: "fail_job",
		ID:   "fail-123",
		Args: map[string]interface{}{
			BodyKey: `{"data":"value"}`,
		},
	}

	err := wrapped(job)
	if !errors.Is(err, expectedErr) {
		t.Errorf("wrapped() = %v, want %v", err, expectedErr)
	}
}

func TestWrapJobHandler_UsesPoolContext(t *testing.T) {
	handler := &testHandler{
		job: testJob{name: "ctx_job"},
	}

	ctx := context.WithValue(context.Background(), "test_key", "test_value")
	wp := &workerPool{ctx: ctx}
	wrapped := wp.wrapJobHandler(handler)

	job := &work.Job{
		Name: "ctx_job",
		ID:   "ctx-123",
		Args: map[string]interface{}{
			BodyKey: `{"msg":"hello"}`,
		},
	}

	if err := wrapped(job); err != nil {
		t.Fatalf("wrapped() returned error: %v", err)
	}

	if handler.lastCtx != ctx {
		t.Error("handler did not receive the pool's context")
	}
	val, ok := handler.lastCtx.Value("test_key").(string)
	if !ok || val != "test_value" {
		t.Errorf("context value = %q, want %q", val, "test_value")
	}
}

func TestWrapJobHandler_NilContext_FallsBackToBackground(t *testing.T) {
	handler := &testHandler{
		job: testJob{name: "bg_job"},
	}

	wp := &workerPool{} // ctx is nil
	wrapped := wp.wrapJobHandler(handler)

	job := &work.Job{
		Name: "bg_job",
		ID:   "bg-123",
		Args: map[string]interface{}{
			BodyKey: `{"data":"ok"}`,
		},
	}

	if err := wrapped(job); err != nil {
		t.Fatalf("wrapped() returned error: %v", err)
	}

	if handler.lastCtx == nil {
		t.Fatal("handler received nil context")
	}
}

func TestTestJob_ImplementsInterfaces(t *testing.T) {
	// Compile-time check that testJob satisfies Job.
	var _ Job = testJob{}

	// Compile-time check that testHandler satisfies JobHandler.
	var _ JobHandler = &testHandler{}
}

func TestJobHandler_OptionsApplied(t *testing.T) {
	job := testJob{
		name: "priority_job",
		opts: []JobOption{
			WithMaxFails(2),
			WithMaxConcurrency(3),
			WithHighPriority(),
		},
	}

	opts := work.JobOptions{
		Priority: 1,
		MaxFails: 4,
	}
	for _, o := range job.Options() {
		o(&opts)
	}

	if opts.MaxFails != 2 {
		t.Errorf("MaxFails = %d, want 2", opts.MaxFails)
	}
	if opts.MaxConcurrency != 3 {
		t.Errorf("MaxConcurrency = %d, want 3", opts.MaxConcurrency)
	}
	if opts.Priority != 10 {
		t.Errorf("Priority = %d, want 10", opts.Priority)
	}
}

func TestPanicRecovery_ReturnsError(t *testing.T) {
	job := &work.Job{ID: "j1", Name: "boom"}

	err := panicRecovery(job, func() error { panic("kaboom") })
	if err == nil {
		t.Fatal("a panicking job returned no error, so it would be recorded as a success")
	}
	if !strings.Contains(err.Error(), "kaboom") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("error = %q, want it to name the job and the panic value", err)
	}

	// Without a panic the handler's result passes through unchanged.
	if err := panicRecovery(job, func() error { return nil }); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	want := errors.New("handler failed")
	if err := panicRecovery(job, func() error { return want }); err != want {
		t.Errorf("error = %v, want %v", err, want)
	}
}
