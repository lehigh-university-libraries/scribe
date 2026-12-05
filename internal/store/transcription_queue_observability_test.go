package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	dbgen "github.com/lehigh-university-libraries/scribe/internal/db"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestClaimableQueueSnapshotUsesWorkerEligibilityAndDatabaseAge(t *testing.T) {
	databasePool := annotationTestDB(t)
	ctx := context.Background()
	suffix := uuid.NewString()
	canvasURI := "https://source.example/canvas/queue-observability-" + suffix
	workspaceID, imageID := createAnnotationTestResource(t, databasePool, suffix, canvasURI)
	processingContext := createAnnotationTestContext(t, databasePool, suffix)
	if _, err := store.NewAnnotationStore(databasePool).SavePage(
		ctx,
		canonicalTestPage(t, workspaceID, imageID, canvasURI, "queued"),
		0,
	); err != nil {
		t.Fatalf("SavePage: %v", err)
	}
	jobStore := store.NewTranscriptionJobStore(databasePool)
	baseline, err := jobStore.ClaimableQueueSnapshot(ctx)
	if err != nil {
		t.Fatalf("ClaimableQueueSnapshot(baseline): %v", err)
	}
	jobID, err := jobStore.Create(ctx, imageID, processingContext)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	queue, err := jobStore.WorkspaceQueueSummary(ctx, workspaceID)
	if err != nil || queue.ItemsWithWaitingPages != 1 || queue.WaitingPages != 1 || queue.ProcessingPages != 0 {
		t.Fatalf("workspace queue with pending page = %+v, %v", queue, err)
	}
	var itemID string
	if err := databasePool.QueryRowContext(ctx, `SELECT item_id FROM item_images WHERE id = ?`, imageID).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	secondCanvas := canvasURI + "-2"
	secondImage, err := store.NewItemStore(databasePool).AddImage(ctx, dbgen.CreateItemImageParams{
		ItemID: itemID, Sequence: 1, ImageURL: "https://source.example/image/" + suffix + "-2.jpg", CanvasURI: secondCanvas, Width: 10000, Height: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewAnnotationStore(databasePool).SavePage(ctx, canonicalTestPage(t, workspaceID, secondImage.ID, secondCanvas, "queued"), 0); err != nil {
		t.Fatal(err)
	}
	secondJobID, err := jobStore.Create(ctx, secondImage.ID, processingContext)
	if err != nil {
		t.Fatal(err)
	}
	queue, err = jobStore.WorkspaceQueueSummary(ctx, workspaceID)
	if err != nil || queue.ItemsWithWaitingPages != 1 || queue.WaitingPages != 2 || queue.ProcessingPages != 0 {
		t.Fatalf("workspace queue with two pages on one item = %+v, %v", queue, err)
	}
	if _, err := databasePool.ExecContext(ctx, `DELETE FROM transcription_jobs WHERE id = ?`, secondJobID); err != nil {
		t.Fatal(err)
	}
	if transcribed, err := jobStore.WorkspaceTranscribedPages(ctx, workspaceID); err != nil || transcribed != 2 {
		t.Fatalf("transcribed pages after deleting a terminal-age job = %d, %v; want both annotated pages", transcribed, err)
	}
	if transcribed, err := jobStore.WorkspaceTranscribedPages(ctx, 0); err != nil || transcribed != 0 {
		t.Fatalf("other workspace transcribed pages = %d, %v", transcribed, err)
	}
	otherQueue, err := jobStore.WorkspaceQueueSummary(ctx, 0)
	if err != nil || otherQueue.ItemsWithWaitingPages != 0 || otherQueue.WaitingPages != 0 || otherQueue.ProcessingPages != 0 {
		t.Fatalf("other workspace queue = %+v, %v", otherQueue, err)
	}
	if _, err := databasePool.ExecContext(ctx, `UPDATE transcription_jobs SET created_at = CURRENT_TIMESTAMP() - INTERVAL 2 MINUTE WHERE id = ?`, jobID); err != nil {
		t.Fatalf("age queued job: %v", err)
	}

	snapshot, err := jobStore.ClaimableQueueSnapshot(ctx)
	if err != nil {
		t.Fatalf("ClaimableQueueSnapshot(pending): %v", err)
	}
	if snapshot.Depth != baseline.Depth+1 || snapshot.OldestAge < 2*time.Minute || snapshot.ExpiredLeases != baseline.ExpiredLeases {
		t.Fatalf("pending snapshot = %+v, baseline = %+v; want one additional old claimable job", snapshot, baseline)
	}

	claimed, err := jobStore.ClaimPendingByID(ctx, jobID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimPendingByID = %+v, %v", claimed, err)
	}
	queue, err = jobStore.WorkspaceQueueSummary(ctx, workspaceID)
	if err != nil || queue.ItemsWithWaitingPages != 0 || queue.WaitingPages != 0 || queue.ProcessingPages != 1 {
		t.Fatalf("workspace queue with processing page = %+v, %v", queue, err)
	}
	snapshot, err = jobStore.ClaimableQueueSnapshot(ctx)
	if err != nil {
		t.Fatalf("ClaimableQueueSnapshot(running): %v", err)
	}
	if snapshot.Depth != baseline.Depth || snapshot.ExpiredLeases != baseline.ExpiredLeases {
		t.Fatalf("leased snapshot = %+v, baseline = %+v; leased job must not remain claimable", snapshot, baseline)
	}
	if baseline.Depth == 0 && snapshot.OldestAge != 0 {
		t.Fatalf("leased snapshot oldest age = %s, want zero with an empty baseline", snapshot.OldestAge)
	}

	if _, err := databasePool.ExecContext(ctx, `UPDATE transcription_jobs SET lease_until = CURRENT_TIMESTAMP() - INTERVAL 1 SECOND WHERE id = ?`, jobID); err != nil {
		t.Fatalf("expire job lease: %v", err)
	}
	snapshot, err = jobStore.ClaimableQueueSnapshot(ctx)
	if err != nil {
		t.Fatalf("ClaimableQueueSnapshot(expired): %v", err)
	}
	if snapshot.Depth != baseline.Depth+1 || snapshot.OldestAge < 2*time.Minute || snapshot.ExpiredLeases != baseline.ExpiredLeases+1 {
		t.Fatalf("expired snapshot = %+v, baseline = %+v; want one additional old claimable lease", snapshot, baseline)
	}
}

func TestClaimableQueueSnapshotRequiresStore(t *testing.T) {
	t.Parallel()

	if _, err := (*store.TranscriptionJobStore)(nil).ClaimableQueueSnapshot(context.Background()); err == nil {
		t.Fatal("nil store snapshot succeeded")
	}
}
