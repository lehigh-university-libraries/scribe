package server

import (
	"context"
	"testing"
	"time"

	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestEmergencyStopInterruptsActiveWorker(t *testing.T) {
	openTestDB(t)
	started := make(chan struct{})
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, _ int) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}}
	h, id := checkpointJob(t, ocr, 1, 2)
	t.Cleanup(func() { _, _ = h.transcriptionJobs.SetProcessingPaused(context.Background(), false) })
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(context.Background(), id) }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not start")
	}
	if _, err := h.transcriptionJobs.SetProcessingPaused(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(12 * time.Second):
		t.Fatal("worker did not stop after cancellation")
	}
	job, err := h.transcriptionJobs.Get(context.Background(), id)
	if err != nil || job.Status != store.TranscriptionJobStatusCanceled {
		t.Fatalf("job=%+v err=%v", job, err)
	}
}
