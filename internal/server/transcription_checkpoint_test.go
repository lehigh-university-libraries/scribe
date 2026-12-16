package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lehigh-university-libraries/scribe/internal/config"
	dbstore "github.com/lehigh-university-libraries/scribe/internal/db"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/models"
	"github.com/lehigh-university-libraries/scribe/internal/providerregistry"
	"github.com/lehigh-university-libraries/scribe/internal/store"
	"github.com/lehigh-university-libraries/scribe/internal/worklimit"
)

type checkpointOCR struct {
	segmentCapOCR
	calls      atomic.Int32
	transcribe func(context.Context, int) (string, error)
}

func (f *checkpointOCR) TranscribeImageFileWithContext(ctx context.Context, _, _, _ string) (string, error) {
	return f.transcribe(ctx, int(f.calls.Add(1)))
}

func checkpointJob(t *testing.T, ocr *checkpointOCR, concurrency, lineCount int) (*Handler, uint64) {
	return checkpointJobWithProvider(t, ocr, concurrency, lineCount, "ollama", "glm-ocr:bf16")
}

func checkpointJobWithProvider(t *testing.T, ocr *checkpointOCR, concurrency, lineCount int, provider, model string) (*Handler, uint64) {
	t.Helper()
	database := openTestDB(t)
	ctx := context.Background()
	workspace, user := createServerTestWorkspace(t, database)
	canvas := "https://source.example/canvas/" + uniqueName("checkpoint")
	image := createServerTestItemImage(t, database, workspace, user, canvas)
	processing, err := store.NewContextStore(database).Create(ctx, store.Context{
		UserID: &user, WorkspaceID: &workspace, Name: uniqueName("checkpoint"),
		SegmentationModel: "kraken", TranscriptionProvider: provider, TranscriptionModel: model,
	})
	if err != nil {
		t.Fatal(err)
	}
	identity := iiif.PageIdentity{PublicBaseURL: (&Handler{}).publicAnnotationBaseURL(), ItemImageID: image.ID, CanvasURI: canvas}
	lines := []any{
		transcriptionAnnotation("line-1", "line", "original first", canvas, models.BBox{X1: 0, Y1: 0, X2: 100, Y2: 20}),
		transcriptionAnnotation("line-2", "line", "original second", canvas, models.BBox{X1: 0, Y1: 30, X2: 100, Y2: 50}),
	}
	if lineCount == 3 {
		lines = append(lines, transcriptionAnnotation("line-3", "line", "original third", canvas, models.BBox{X1: 0, Y1: 60, X2: 100, Y2: 80}))
	}
	if lineCount > 3 {
		lines = nil
		for i := range lineCount {
			lines = append(lines, transcriptionAnnotation(fmt.Sprintf("line-%d", i+1), "line", "original", canvas, models.BBox{X1: 0, Y1: i * 2, X2: 100, Y2: i*2 + 1}))
		}
	}
	if lineCount == 0 {
		lines = nil
	}
	payload, err := iiif.NewAnnotationPage(identity, lines)
	if err != nil {
		t.Fatal(err)
	}
	pageID, err := iiif.CanonicalPageID(identity.PublicBaseURL, image.ID)
	if err != nil {
		t.Fatal(err)
	}
	annotations := store.NewAnnotationStore(database)
	if _, err := annotations.SavePage(ctx, store.AnnotationPage{WorkspaceID: workspace, ItemImageID: image.ID, PageID: pageID, CanvasURI: canvas, Payload: string(payload)}, 0); err != nil {
		t.Fatal(err)
	}
	jobs := store.NewTranscriptionJobStore(database)
	id, err := jobs.Create(ctx, image.ID, processing)
	if err != nil {
		t.Fatal(err)
	}
	limiter, err := worklimit.NewHierarchical(concurrency, concurrency, concurrency)
	if err != nil {
		t.Fatal(err)
	}
	return &Handler{items: store.NewItemStore(database), annotations: annotations, transcriptionJobs: jobs,
		processingLimiter: limiter, ocr: ocr, ocrRuns: store.NewOCRRunStore(database),
		imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) {
			return "fixture", func() {}, nil
		},
	}, id
}

func awaitCheckpointCall(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("provider call did not start")
	}
}

func claimCheckpointTestJob(t *testing.T, jobs *store.TranscriptionJobStore, imageID uint64, processing store.Context) *store.TranscriptionJob {
	t.Helper()
	id, err := jobs.Create(context.Background(), imageID, processing)
	if err != nil {
		t.Fatal(err)
	}
	job, err := jobs.ClaimPendingByID(context.Background(), id)
	if err != nil || job == nil {
		t.Fatalf("claim test job: %v", err)
	}
	return job
}

func TestQueuedTranscriptionUsesOnePageRequest(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, _ int) (string, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return `{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"},{"id":3,"text":"three"}]}`, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
	h, id := checkpointJob(t, ocr, 2, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	awaitCheckpointCall(t, entered)
	if ocr.calls.Load() != 1 {
		t.Fatal("page must use one provider request")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	job, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != store.TranscriptionJobStatusCompleted || job.CompletedSegments != 3 || ocr.calls.Load() != 1 {
		t.Fatalf("job = %+v; calls = %d", job, ocr.calls.Load())
	}
}

func TestQueuedTranscriptionResumesAfterCancellation(t *testing.T) {
	entered := make(chan struct{}, 1)
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, call int) (string, error) {
		if call == 1 {
			entered <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		}
		return `{"lines":[{"id":1,"text":"checkpoint result"},{"id":2,"text":"checkpoint result"}]}`, nil
	}}
	h, id := checkpointJob(t, ocr, 1, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	awaitCheckpointCall(t, entered)
	job, err := h.transcriptionJobs.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := h.transcriptionJobs.Checkpoint(context.Background(), fence)
	if err != nil {
		t.Fatal(err)
	}
	results, err := h.transcriptionJobs.LineCheckpoints(context.Background(), fence)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("checkpoint successes = %d", len(results))
	}
	if strings.Contains(checkpoint, "checkpoint result") {
		t.Fatal("line success rewrote the segmented-page checkpoint")
	}
	page, err := h.annotations.LoadPage(context.Background(), job.WorkspaceID, job.ItemImageID)
	if err != nil || page.Revision != job.InputRevision {
		t.Fatalf("checkpoint modified canonical page: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled provider was not joined")
	}
	if _, err := openTestDB(t).ExecContext(context.Background(), "UPDATE transcription_jobs SET lease_until = CASE WHEN status = 'running' THEN DATE_SUB(NOW(), INTERVAL 1 SECOND) ELSE NULL END, retry_after = NULL WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if err := h.processQueuedTranscriptionJob(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if ocr.calls.Load() != 2 {
		t.Fatalf("provider calls = %d, want 2 (canceled page request retried)", ocr.calls.Load())
	}
	if ocr.segmentationCalls != 1 {
		t.Fatalf("segmentation calls = %d, want one across retries", ocr.segmentationCalls)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(context.Background(), fence, "", checkpoint); !errors.Is(err, store.ErrTranscriptionJobFence) {
		t.Fatalf("stale write = %v", err)
	}
	job, err = h.transcriptionJobs.Get(context.Background(), id)
	if err != nil || job.CompletedSegments != 2 || job.AttemptCount != 2 || job.Status != store.TranscriptionJobStatusCompleted {
		t.Fatalf("resumed job = %+v / %v", job, err)
	}
}

func TestAllCheckpointedLinesCompleteWithoutProviderCalls(t *testing.T) {
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "unexpected", nil }}
	h, id := checkpointJob(t, ocr, 1, 2)
	ctx := context.Background()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	page, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(page.Payload), &document); err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", page.Payload); err != nil {
		t.Fatal(err)
	}
	for _, item := range document["items"].([]any) {
		payload, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, item.(map[string]any)["id"].(string), string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := openTestDB(t).ExecContext(ctx, "UPDATE transcription_jobs SET lease_until = DATE_SUB(NOW(), INTERVAL 1 SECOND) WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if err := h.processQueuedTranscriptionJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	completed, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil || completed.CompletedSegments != 2 || completed.AttemptCount != 2 || completed.Status != store.TranscriptionJobStatusCompleted || ocr.calls.Load() != 0 {
		t.Fatalf("checkpoint completion = %+v / %v; calls %d", completed, err, ocr.calls.Load())
	}
}

func TestTranscriptionCheckpointEnforcesLeaseAndRevisionFence(t *testing.T) {
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "unused", nil }}
	h, id := checkpointJob(t, ocr, 1, 2)
	ctx := context.Background()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*store.TranscriptionAttemptFence){
		func(f *store.TranscriptionAttemptFence) { f.AttemptNumber++ },
		func(f *store.TranscriptionAttemptFence) { f.InputRevision++ },
		func(f *store.TranscriptionAttemptFence) { f.LeaseToken = "stale" },
	} {
		stale := fence
		change(&stale)
		if err := h.transcriptionJobs.SaveCheckpoint(ctx, stale, "", "{}"); !errors.Is(err, store.ErrTranscriptionJobFence) {
			t.Fatalf("stale write: %v", err)
		}
		if _, err := h.transcriptionJobs.Checkpoint(ctx, stale); !errors.Is(err, store.ErrTranscriptionJobFence) {
			t.Fatalf("stale read: %v", err)
		}
	}
	if _, err := openTestDB(t).ExecContext(ctx, "UPDATE transcription_jobs SET lease_until = DATE_SUB(NOW(), INTERVAL 1 SECOND) WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", "{}"); !errors.Is(err, store.ErrTranscriptionJobFence) {
		t.Fatalf("expired lease write: %v", err)
	}
	if _, err := h.transcriptionJobs.Checkpoint(ctx, fence); !errors.Is(err, store.ErrTranscriptionJobFence) {
		t.Fatalf("expired lease read: %v", err)
	}
	if err := h.transcriptionJobs.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", "{}"); !errors.Is(err, store.ErrTranscriptionJobFence) {
		t.Fatalf("canceled write: %v", err)
	}
}

func TestCheckpointCannotOverwriteNewHumanRevision(t *testing.T) {
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "unexpected", nil }}
	h, id := checkpointJob(t, ocr, 1, 2)
	ctx := context.Background()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	page, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	page.Payload = strings.ReplaceAll(page.Payload, "original first", "human correction")
	if _, err := h.annotations.SavePage(ctx, page, page.Revision); err != nil {
		t.Fatal(err)
	}
	if err := h.processClaimedTranscriptionJob(ctx, job); err == nil {
		t.Fatal("accepted a newer canonical revision")
	}
	if ocr.calls.Load() != 0 {
		t.Fatal("provider called for stale input")
	}
	current, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil || !strings.Contains(current.Payload, "human correction") {
		t.Fatalf("human correction lost: %v", err)
	}
}

func TestQueuedTranscriptionDeadlineJoinsProviderCalls(t *testing.T) {
	entered := make(chan struct{}, 2)
	var active atomic.Int32
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, _ int) (string, error) {
		active.Add(1)
		defer active.Add(-1)
		entered <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	h, id := checkpointJob(t, ocr, 2, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	awaitCheckpointCall(t, entered)
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline result: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deadline did not stop worker")
	}
	if active.Load() != 0 {
		t.Fatal("provider calls outlived the request")
	}
}

func TestCorruptCheckpointFallsBackToCanonicalPage(t *testing.T) {
	for _, payload := range []string{"broken json", "null", `{"page":null}`, `{"items":null}`} {
		t.Run(payload, func(t *testing.T) {
			ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
				return `{"lines":[{"id":1,"text":"fresh result"},{"id":2,"text":"fresh result"}]}`, nil
			}}
			h, id := checkpointJob(t, ocr, 2, 2)
			ctx := context.Background()
			job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
			if err != nil || job == nil {
				t.Fatalf("claim: %v", err)
			}
			fence, err := job.Fence()
			if err != nil {
				t.Fatal(err)
			}
			if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", payload); err != nil {
				t.Fatal(err)
			}
			if err := h.processClaimedTranscriptionJob(ctx, job); err != nil {
				t.Fatal(err)
			}
			if ocr.calls.Load() != 1 {
				t.Fatalf("calls = %d, want fresh canonical transcription", ocr.calls.Load())
			}
			assertNoCheckpointRows(t, id)
		})
	}
}

func assertNoCheckpointRows(t *testing.T, id uint64) {
	t.Helper()
	var count int
	if err := openTestDB(t).QueryRow("SELECT COUNT(*) FROM transcription_job_checkpoints WHERE job_id = ?", id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("job %d retains %d checkpoints", id, count)
	}
}

func TestCheckpointTerminalAndDeletionCleanup(t *testing.T) {
	for _, outcome := range []string{"cancel-running", "cancel-pending", "batch-cancel-running", "batch-cancel-pending", "permanent-failure", "expired-final-attempt", "supersede-running", "supersede-pending", "delete-image", "delete-item"} {
		t.Run(outcome, func(t *testing.T) {
			ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "unused", nil }}
			h, id := checkpointJob(t, ocr, 1, 2)
			ctx := context.Background()
			job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
			if err != nil || job == nil {
				t.Fatalf("claim: %v", err)
			}
			fence, err := job.Fence()
			if err != nil {
				t.Fatal(err)
			}
			if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", `{"items":[]}`); err != nil {
				t.Fatal(err)
			}
			if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "line", `{"id":"line"}`); err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(outcome, "pending") {
				if err := h.transcriptionJobs.Fail(ctx, fence, "retryable failure"); err != nil {
					t.Fatal(err)
				}
				var count int
				if err := openTestDB(t).QueryRow("SELECT COUNT(*) FROM transcription_job_checkpoints WHERE job_id = ?", id).Scan(&count); err != nil || count != 2 {
					t.Fatalf("retry dropped checkpoints: %d / %v", count, err)
				}
			}
			switch outcome {
			case "batch-cancel-running", "batch-cancel-pending":
				batchID := uniqueName("checkpoint-batch")
				database := openTestDB(t)
				_, err = database.ExecContext(ctx, `INSERT INTO upload_batches
 (workspace_id,id,item_id,context_id,context_scope_id,context_snapshot,request_hash,creation_token,status)
 SELECT j.workspace_id, ?, i.item_id, j.context_id, j.context_scope_id, j.context_snapshot, ?, ?, 'in_progress'
 FROM transcription_jobs j JOIN item_images i ON i.id = j.item_image_id WHERE j.id = ?`, batchID, strings.Repeat("0", 64), batchID, id)
				if err == nil {
					_, err = database.ExecContext(ctx, `INSERT INTO upload_batch_files
 (workspace_id,batch_id,sequence,filename,size,content_sha256,status,item_image_id,transcription_job_id)
 SELECT workspace_id, ?, 1, 'page.png', 1, ?, 'completed', item_image_id, id
 FROM transcription_jobs WHERE id = ?`, batchID, strings.Repeat("0", 64), id)
				}
				if err == nil {
					_, err = h.items.CancelUploadBatch(ctx, job.WorkspaceID, batchID)
				}
			case "cancel-running", "cancel-pending":
				err = h.transcriptionJobs.Cancel(ctx, id)
			case "permanent-failure":
				err = h.transcriptionJobs.PermanentlyFailWithWebhookEvent(ctx, fence, "permanent failure", "", "", "", "")
			case "expired-final-attempt":
				_, err = openTestDB(t).Exec("UPDATE transcription_jobs SET max_attempts = attempt_count, lease_until = DATE_SUB(NOW(),INTERVAL 1 SECOND) WHERE id = ?", id)
				if err == nil {
					_, err = h.transcriptionJobs.ClaimPendingByID(ctx, id)
				}
			case "supersede-running", "supersede-pending":
				var processing store.Context
				err = json.Unmarshal(job.ContextSnapshot, &processing)
				if err == nil {
					processing.ID = 0
					processing.Name = uniqueName("superseding")
					processing, err = store.NewContextStore(openTestDB(t)).Create(ctx, processing)
				}
				if err == nil {
					_, err = h.transcriptionJobs.Create(ctx, job.ItemImageID, processing)
				}
			case "delete-image":
				err = h.items.DeleteItemImageForWorkspace(ctx, job.ItemImageID, job.WorkspaceID)
			case "delete-item":
				image, loadErr := h.items.GetImage(ctx, job.ItemImageID)
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				err = h.items.DeleteForWorkspace(ctx, image.ItemID, job.WorkspaceID)
			}
			if err != nil {
				t.Fatal(err)
			}
			assertNoCheckpointRows(t, id)
			if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "line", "stale"); !errors.Is(err, store.ErrTranscriptionJobFence) {
				t.Fatalf("terminal checkpoint resurrected: %v", err)
			}
		})
	}
}

func TestSchedulingDoesNotReserveUnusedCapacity(t *testing.T) {
	previous := config.Get()
	configured := previous
	configured.Config.LLM.LineTranscribeConcurrency = 1
	config.Init(configured)
	t.Cleanup(func() { config.Init(previous) })
	entered := make(chan struct{}, 1)
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, _ int) (string, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}}
	h, id := checkpointJob(t, ocr, 2, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	awaitCheckpointCall(t, entered)
	job, err := h.transcriptionJobs.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var processing store.Context
	if err := json.Unmarshal(job.ContextSnapshot, &processing); err != nil {
		t.Fatal(err)
	}
	otherCtx, otherCancel := context.WithTimeout(context.Background(), time.Second)
	defer otherCancel()
	release, err := h.processingLimiter.Acquire(otherCtx, job.WorkspaceID, processingLimitProvider(processing))
	if err != nil {
		t.Fatalf("scheduler reserved unused provider capacity: %v", err)
	}
	release()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not join")
	}
}

func TestCorruptLineCheckpointFallsBackToCanonicalPage(t *testing.T) {
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
		return `{"lines":[{"id":1,"text":"fresh"},{"id":2,"text":"fresh"}]}`, nil
	}}
	h, id := checkpointJob(t, ocr, 2, 2)
	ctx := context.Background()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	page, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", page.Payload); err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "wrong-line", `null`); err != nil {
		t.Fatal(err)
	}
	if err := h.processClaimedTranscriptionJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	if ocr.calls.Load() != 1 {
		t.Fatalf("calls = %d", ocr.calls.Load())
	}
	assertNoCheckpointRows(t, id)
}

func TestQueuedTranscriptionZeroConcurrencyDefaults(t *testing.T) {
	previous := config.Get()
	configured := previous
	configured.Config.LLM.LineTranscribeConcurrency = 0
	config.Init(configured)
	t.Cleanup(func() { config.Init(previous) })
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
		return `{"lines":[{"id":1,"text":"defaulted"},{"id":2,"text":"defaulted"}]}`, nil
	}}
	h, id := checkpointJob(t, ocr, 2, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("zero concurrency hung the job")
	}
}

func TestItemDeletionAndCheckpointWritesUseConsistentLockOrder(t *testing.T) {
	for attempt := 0; attempt < 10; attempt++ {
		ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "unused", nil }}
		h, id := checkpointJob(t, ocr, 1, 2)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
		if err != nil || job == nil {
			t.Fatalf("claim: %v", err)
		}
		fence, err := job.Fence()
		if err != nil {
			t.Fatal(err)
		}
		image, err := h.items.GetImage(ctx, job.ItemImageID)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.transcriptionJobs.SaveCheckpoint(ctx, fence, "line", "initial"); err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			close(started)
			for write := 0; write < 25; write++ {
				var writeErr error
				if attempt%4 < 2 {
					writeErr = h.transcriptionJobs.SaveCheckpoint(ctx, fence, "line", strings.Repeat("x", write+1))
				} else {
					var events []store.EventOutboxRecord
					event := h.newCloudEvent("dev.scribe.transcription.task.completed", subjectForAnnotation(image.ID, "line"), nil)
					writeErr = appendTaskEvent(&events, event)
					if writeErr == nil {
						writeErr = h.transcriptionJobs.SavePageProgress(ctx, fence, job.WorkspaceID, map[string]string{"line": "{}"}, events, write+1, 0, "{}")
					}
				}
				if err := writeErr; err != nil {
					if errors.Is(err, store.ErrTranscriptionJobFence) {
						done <- nil
					} else {
						done <- err
					}
					return
				}
			}
			done <- nil
		}()
		<-started
		if attempt%2 == 0 {
			err = h.items.DeleteForWorkspace(ctx, image.ItemID, job.WorkspaceID)
		} else {
			err = h.items.DeleteItemImageForWorkspace(ctx, image.ID, job.WorkspaceID)
		}
		if err != nil {
			t.Fatalf("delete while checkpointing: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("checkpoint while deleting: %v", err)
		}
		assertNoCheckpointRows(t, id)
	}
}

func TestDensePageProgress(t *testing.T) {
	for _, count := range []int{40, 120} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			var results []string
			for i := range 40 {
				results = append(results, fmt.Sprintf(`{"id":%d,"text":"line %d"}`, i+1, i+1))
			}
			ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
				return `{"lines":[` + strings.Join(results, ",") + `]}`, nil
			}}
			h, id := checkpointJob(t, ocr, 3, count)
			start := time.Now()
			if err := h.processQueuedTranscriptionJob(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			t.Log(time.Since(start))
			job, err := h.transcriptionJobs.Get(t.Context(), id)
			if err != nil || job.CompletedSegments != count || job.FailedSegments != 0 || ocr.calls.Load() != int32(count/40) {
				t.Fatalf("job=%+v err=%v calls=%d", job, err, ocr.calls.Load())
			}
			events, err := h.transcriptionJobs.ListEventOutboxAfterForWorkspace(t.Context(), 0, job.WorkspaceID, 2*count+10)
			if err != nil {
				t.Fatal(err)
			}
			var tasks []store.EventOutboxRecord
			for _, event := range events {
				if strings.HasPrefix(event.EventType, "dev.scribe.transcription.task.") {
					tasks = append(tasks, event)
				}
			}
			if len(tasks) != 2*count {
				t.Fatalf("got %d task events", len(tasks))
			}
			for i := range count {
				start, end := tasks[2*i], tasks[2*i+1]
				if !strings.HasSuffix(start.EventType, ".started") || !strings.HasSuffix(end.EventType, ".completed") || start.Subject != end.Subject {
					t.Fatalf("incorrect event pair for line %d", i+1)
				}
				var event cloudEvent
				if err := json.Unmarshal([]byte(end.BodyJSON), &event); err != nil || event.Data["completedSegments"] != float64(i+1) {
					t.Fatalf("invalid progress for line %d: %v", i+1, err)
				}
			}
		})
	}
}

func TestLocalJobOverlapsLineRequests(t *testing.T) {
	openTestDB(t)
	old := config.Get()
	cfg := old.Config
	cfg.LLM.Chandra.URL = "http://127.0.0.1:1"
	cfg.LLM.Chandra.Audience = ""
	cfg.LLM.LineTranscribeConcurrency = 2
	config.Init(config.Runtime{Config: cfg})
	t.Cleanup(func() { config.Init(old) })
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, call int) (string, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return fmt.Sprintf("result %d", call), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
	h, id := checkpointJobWithProvider(t, ocr, 3, 3, "chandra", "chandra2-bf16")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.processQueuedTranscriptionJob(ctx, id) }()
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("job ended before requests overlapped: %v", err)
		case <-ctx.Done():
			<-done
			t.Fatal("requests did not overlap")
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ocr.calls.Load() != 3 {
		t.Fatalf("calls=%d", ocr.calls.Load())
	}
}

func TestPageProgressLocksDeliveryWorkspace(t *testing.T) {
	h, id := checkpointJob(t, &checkpointOCR{}, 1, 2)
	ctx := t.Context()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	var events []store.EventOutboxRecord
	event := h.newCloudEvent("dev.scribe.transcription.task.completed", subjectForAnnotation(job.ItemImageID, "line"), nil)
	if err := appendTaskEvent(&events, event); err != nil {
		t.Fatal(err)
	}

	save := func(ctx context.Context, workspaceID uint64) error {
		return h.transcriptionJobs.SavePageProgress(ctx, fence, workspaceID, map[string]string{"line": "{}"}, events, 1, 0, "{}")
	}
	pool := openTestDB(t)
	otherWorkspace, _ := createServerTestWorkspace(t, pool)
	if err := save(ctx, otherWorkspace); !errors.Is(err, store.ErrTranscriptionJobFence) {
		t.Fatalf("wrong delivery workspace: %v", err)
	}

	// A subscription writer must block progress before it locks the job.
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := dbstore.New(tx).LockWorkspace(ctx, job.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	blocked, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	err = save(blocked, job.WorkspaceID)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("workspace lock wait: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	results, err := h.transcriptionJobs.LineCheckpoints(ctx, fence)
	if err != nil || len(results) != 0 {
		t.Fatalf("uncommitted checkpoints=%v err=%v", results, err)
	}
	// Upload quota checks and other progress writers take shared locks.
	reader, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Rollback() }()
	if _, err := dbstore.New(reader).LockWorkspaceForUseManual(ctx, job.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	shared, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if err := save(shared, job.WorkspaceID); err != nil {
		t.Fatal(err)
	}
}

func TestPageProgressKeepsLastResultAfterUnreadableBatch(t *testing.T) {
	h, id := checkpointJob(t, &checkpointOCR{}, 1, 2)
	ctx := t.Context()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	fence, err := job.Fence()
	if err != nil {
		t.Fatal(err)
	}
	const last = `{"id":"line-1"}`
	if err := h.transcriptionJobs.SavePageProgress(ctx, fence, job.WorkspaceID, map[string]string{"line-1": last}, nil, 1, 0, last); err != nil {
		t.Fatal(err)
	}
	if err := h.transcriptionJobs.SavePageProgress(ctx, fence, job.WorkspaceID, nil, nil, 1, 1, ""); err != nil {
		t.Fatal(err)
	}
	updated, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil || updated.LastResultAnnotationJSON != last || updated.FailedSegments != 1 {
		t.Fatalf("progress=%+v err=%v", updated, err)
	}
}

func TestHostedLineJobLeavesProviderCapacityFree(t *testing.T) {
	openTestDB(t)
	old := config.Get()
	cfg := old.Config
	const base = "http://127.0.0.1:1"
	const audience = "https://ocr-1.example"
	cfg.LLM.Chandra.URL = base
	cfg.LLM.Chandra.Audience = ""
	cfg.HostedReplicas = map[string][]config.ModelEndpoint{base: {{URL: audience, Audience: audience}}}
	cfg.LLM.LineTranscribeConcurrency = 5
	config.Init(config.Runtime{Config: cfg})
	t.Cleanup(func() { config.Init(old) })
	ctx, cancel := context.WithTimeout(providerregistry.WithWorkerNumber(t.Context(), 1), 5*time.Second)
	defer cancel()
	const model = "chandra2-bf16"
	entered := make(chan struct{}, 3)
	finish := make(chan struct{})
	ocr := &checkpointOCR{transcribe: func(ctx context.Context, call int) (string, error) {
		provider, _ := providerregistry.New(cfg).ForWorker(ctx).Provider("chandra")
		endpoint := provider.EndpointForModel(model)
		if endpoint.Audience != audience {
			return "", fmt.Errorf("unexpected endpoint %+v", endpoint)
		}
		entered <- struct{}{}
		release, err := providerregistry.AcquireHostedRoute(ctx, endpoint)
		if err != nil {
			return "", err
		}
		defer release()
		select {
		case <-finish:
			return fmt.Sprintf("line %d", call), nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
	h, id := checkpointJobWithProvider(t, ocr, 3, 3, "chandra", model)
	job, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { defer close(done); done <- h.processQueuedTranscriptionJob(ctx, id) }()
	defer func() { cancel(); <-done }()
	awaitCheckpointCall(t, entered)
	select {
	case <-entered:
		t.Fatal("another line reserved quota while the first held the hosted route")
	case <-time.After(150 * time.Millisecond):
	}
	otherCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	for range 2 {
		release, err := h.processingLimiter.Acquire(otherCtx, job.WorkspaceID+1, processingLimitProvider(store.Context{TranscriptionProvider: "chandra", TranscriptionModel: model}))
		if err != nil {
			t.Fatalf("hosted job reserved spare quota: %v", err)
		}
		defer release()
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ocr.calls.Load() != 3 {
		t.Fatalf("calls=%d", ocr.calls.Load())
	}
}
