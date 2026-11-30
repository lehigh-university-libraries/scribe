package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lehigh-university-libraries/scribe/internal/originmigration"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestOriginRewritePreservesCanonicalPublicationReviewAndSearch(t *testing.T) {
	pool := annotationTestDB(t)
	ctx := context.Background()
	from, to := "https://rewrite-"+uuid.NewString()+".example", "https://onprem-"+uuid.NewString()+".example"
	canvas := from + "/canvas/" + uuid.NewString()
	workspace, image := createAnnotationTestResource(t, pool, uuid.NewString(), canvas)
	pages := store.NewAnnotationStore(pool)
	text := from + "/this-is-literal-OCR-text"
	page := canonicalTestPage(t, workspace, image, canvas, text)
	page.PageID = strings.ReplaceAll(page.PageID, "https://scribe.example", from)
	page.Payload = strings.ReplaceAll(page.Payload, "https://scribe.example", from)
	saved, err := pages.SavePage(ctx, page, 0)
	if err != nil {
		t.Fatal(err)
	}
	indexBefore, err := pages.SearchIndex(ctx, workspace, image)
	if err != nil || len(indexBefore) != 1 {
		t.Fatalf("initial index: %v", err)
	}
	oldID := indexBefore[0].ID
	if err := pages.SetLineReview(ctx, workspace, image, saved.Revision, []string{oldID}, true); err != nil {
		t.Fatal(err)
	}
	subscription := createWebhookTestSubscription(t, pool, workspace)
	eventID := "origin-rewrite-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec("DELETE FROM webhook_deliveries WHERE event_id = ?", eventID)
		_, _ = pool.Exec("DELETE FROM event_outbox WHERE event_id = ?", eventID)
	})
	if _, err := pages.PublishPage(ctx, workspace, image, store.AnnotationPublicationOptions{ExpectedRevision: saved.Revision, EventID: eventID, Subject: fmt.Sprintf("/item-images/%d", image)}); err != nil {
		t.Fatal(err)
	}
	rebuild := func(ctx context.Context, tx *sql.Tx) error { return store.RebuildOriginProjections(ctx, tx, from, to) }
	processingContext := createAnnotationTestContext(t, pool, uuid.NewString())
	jobs := store.NewTranscriptionJobStore(pool)
	job, err := jobs.Create(ctx, image, processingContext)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := originmigration.Rewrite(ctx, pool, "scribe", from, to, false, io.Discard, rebuild); err == nil {
		t.Fatal("unfinished work was accepted")
	}
	if err := jobs.Cancel(ctx, job); err != nil {
		t.Fatal(err)
	}
	for attempt, dry := range []bool{true, false, false} {
		count, err := originmigration.Rewrite(ctx, pool, "scribe", from, to, dry, io.Discard, rebuild)
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := pages.LoadPage(ctx, workspace, image)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(saved.PageID, from, to, 1)
		if dry {
			want = saved.PageID
		}
		if loaded.PageID != want || loaded.Revision != saved.Revision {
			t.Fatal("identity or revision mismatch")
		}
		assertPageText(t, loaded.Payload, text)
		var body string
		if err := pool.QueryRowContext(ctx, `SELECT e.body_json FROM event_outbox e JOIN webhook_deliveries w ON w.event_id=e.event_id WHERE e.event_id=? AND w.subscription_id=? AND w.status="pending"`, eventID, subscription.ID).Scan(&body); err != nil {
			t.Fatal(err)
		}
		var event struct {
			Data struct {
				AnnotationPageID string `json:"annotationPageId"`
				PublicURL        string `json:"publicUrl"`
				CanvasURI        string `json:"canvasUri"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &event); err != nil {
			t.Fatal(err)
		}
		wantCanvas := strings.Replace(canvas, from, to, 1)
		if dry {
			wantCanvas = canvas
		}
		if event.Data.AnnotationPageID != want || event.Data.PublicURL != want || event.Data.CanvasURI != wantCanvas {
			t.Fatal("pending webhook references were not relocated")
		}
		published, err := pages.LoadPublishedPage(ctx, image)
		if err != nil || published.PageID != want {
			t.Fatalf("publication: %v", err)
		}
		index, err := pages.SearchIndex(ctx, workspace, image)
		if err != nil || len(index) != 1 {
			t.Fatalf("search: %v", err)
		}
		expectedID := strings.Replace(oldID, from, to, 1)
		if dry {
			expectedID = oldID
		}
		if index[0].ID != expectedID {
			t.Fatal("search was not rebuilt")
		}
		reviewed, err := pages.ReviewedLineIDs(ctx, loaded)
		if err != nil || len(reviewed) != 1 || reviewed[0] != expectedID {
			t.Fatalf("review lost: %v", err)
		}
		if attempt < 2 && count == 0 {
			t.Fatal("expected migration work")
		}
		if attempt == 2 && count != 0 {
			t.Fatal("second apply is not idempotent")
		}
	}
	// Prove a projection failure rolls back the canonical rewrite as well.
	failure := func(context.Context, *sql.Tx) error { return errors.New("projection failure") }
	if _, err := originmigration.Rewrite(ctx, pool, "scribe", to, from, false, io.Discard, failure); err == nil {
		t.Fatal("expected projection failure")
	}
	loaded, err := pages.LoadPage(ctx, workspace, image)
	if err != nil || !strings.HasPrefix(loaded.PageID, to+"/") {
		t.Fatal("failed projection committed canonical changes")
	}
}
