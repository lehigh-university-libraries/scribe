package store_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestEmergencyStopCancelsJobsAndBlocksClaimsUntilResumed(t *testing.T) {
	db := annotationTestDB(t)
	ctx := context.Background()
	jobs := store.NewTranscriptionJobStore(db)
	t.Cleanup(func() { _, _ = jobs.SetProcessingPaused(context.Background(), false) })
	var ids []uint64
	var images []uint64
	var contexts []store.Context
	for range 2 {
		suffix := uuid.NewString()
		canvas := "https://source.example/canvas/stop-" + suffix
		workspace, image := createAnnotationTestResource(t, db, "stop-"+suffix, canvas)
		processing := createAnnotationTestContext(t, db, "stop-"+suffix)
		if _, err := store.NewAnnotationStore(db).SavePage(ctx, canonicalTestPage(t, workspace, image, canvas, "text"), 0); err != nil {
			t.Fatal(err)
		}
		id, err := jobs.Create(ctx, image, processing)
		if err != nil {
			t.Fatal(err)
		}
		ids, images, contexts = append(ids, id), append(images, image), append(contexts, processing)
	}
	active, err := jobs.ClaimPendingByID(ctx, ids[0])
	if err != nil || active == nil {
		t.Fatalf("claim=%+v err=%v", active, err)
	}
	fence, err := active.Fence()
	if err != nil {
		t.Fatal(err)
	}
	count, err := jobs.SetProcessingPaused(ctx, true)
	if err != nil || count < 2 {
		t.Fatalf("stop count=%d err=%v", count, err)
	}
	if err := jobs.ExtendLease(ctx, fence, 0); err == nil {
		t.Fatal("canceled worker still owns lease")
	}
	for _, id := range ids {
		job, err := jobs.Get(ctx, id)
		if err != nil || job.Status != store.TranscriptionJobStatusCanceled {
			t.Fatalf("job=%+v err=%v", job, err)
		}
	}
	newID, err := jobs.Create(ctx, images[0], contexts[0])
	if err != nil {
		t.Fatal(err)
	}
	if job, err := jobs.ClaimPendingByID(ctx, newID); err != nil || job != nil {
		t.Fatalf("paused claim=%+v err=%v", job, err)
	}
	if _, err := jobs.SetProcessingPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if job, err := jobs.ClaimPendingByID(ctx, newID); err != nil || job == nil {
		t.Fatalf("resumed claim=%+v err=%v", job, err)
	}
}
