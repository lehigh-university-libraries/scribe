package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestLineReviewsAreScopedRevisionFencedAndInvalidatedByCorrections(t *testing.T) {
	pool := annotationTestDB(t)
	ctx := context.Background()
	pages := store.NewAnnotationStore(pool)
	workspace, image := createAnnotationTestResource(t, pool, uuid.NewString(), "https://example.org/canvas/review")
	other, _ := createAnnotationTestResource(t, pool, uuid.NewString(), "https://example.org/canvas/other-review")
	page, err := pages.SavePage(ctx, canonicalTestPage(t, workspace, image, "https://example.org/canvas/review", "checked"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Items []struct {
			ID          string `json:"id"`
			Granularity string `json:"textGranularity"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(page.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, item := range payload.Items {
		if item.Granularity == "line" {
			id = item.ID
			break
		}
	}
	if id == "" {
		t.Fatal("fixture has no line")
	}
	if err := pages.SetLineReview(ctx, workspace, image, page.Revision, []string{id}, true); err != nil {
		t.Fatal(err)
	}
	if err := pages.SetLineReview(ctx, workspace, image, page.Revision, []string{id}, true); err != nil {
		t.Fatalf("idempotency: %v", err)
	}
	ids, err := pages.ReviewedLineIDs(ctx, page)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("reviewed: %v %v", ids, err)
	}
	if err := pages.SetLineReview(ctx, other, image, page.Revision, []string{id}, true); !errors.Is(err, store.ErrAnnotationPageNotFound) {
		t.Fatalf("tenant boundary: %v", err)
	}
	if err := pages.SetLineReview(ctx, workspace, image, page.Revision, []string{id, "unknown"}, false); !errors.Is(err, store.ErrAnnotationPageResource) {
		t.Fatalf("invalid ID: %v", err)
	}
	ids, err = pages.ReviewedLineIDs(ctx, page)
	if err != nil || len(ids) != 1 {
		t.Fatalf("partial write escaped rollback: %v %v", ids, err)
	}
	page.Payload = replacePageText(t, page.Payload, "corrected")
	next, err := pages.SavePage(ctx, page, page.Revision)
	if err != nil {
		t.Fatal(err)
	}
	ids, err = pages.ReviewedLineIDs(ctx, next)
	if err != nil || len(ids) != 0 {
		t.Fatalf("correction retained review: %v %v", ids, err)
	}
	if err := pages.SetLineReview(ctx, workspace, image, page.Revision, []string{id}, true); !errors.Is(err, store.ErrAnnotationRevisionConflict) {
		t.Fatalf("stale review: %v", err)
	}
	if err := pages.SetLineReview(ctx, workspace, image, next.Revision, []string{id}, true); err != nil {
		t.Fatal(err)
	}
	if err := pages.SetLineReview(ctx, workspace, image, next.Revision, []string{id}, false); err != nil {
		t.Fatal(err)
	}
	ids, err = pages.ReviewedLineIDs(ctx, next)
	if err != nil || len(ids) != 0 {
		t.Fatalf("unreview: %v %v", ids, err)
	}
}

func TestLineReviewsFollowItemAndImageDeletion(t *testing.T) {
	for _, wholeItem := range []bool{false, true} {
		t.Run(fmt.Sprintf("whole-item-%t", wholeItem), func(t *testing.T) {
			pool := annotationTestDB(t)
			ctx := context.Background()
			canvas := "https://example.org/canvas/" + uuid.NewString()
			workspace, image := createAnnotationTestResource(t, pool, uuid.NewString(), canvas)
			pages := store.NewAnnotationStore(pool)
			page, err := pages.SavePage(ctx, canonicalTestPage(t, workspace, image, canvas, "reviewed"), 0)
			if err != nil {
				t.Fatal(err)
			}
			index, err := pages.SearchIndex(ctx, workspace, image)
			if err != nil || len(index) != 1 {
				t.Fatalf("index: %v", err)
			}
			if err := pages.SetLineReview(ctx, workspace, image, page.Revision, []string{index[0].ID}, true); err != nil {
				t.Fatal(err)
			}
			items := store.NewItemStore(pool)
			if wholeItem {
				resource, err := items.GetImageForWorkspace(ctx, image, workspace)
				if err != nil {
					t.Fatal(err)
				}
				if err := items.DeleteForWorkspace(ctx, resource.ItemID, workspace); err != nil {
					t.Fatal(err)
				}
			} else if err := items.DeleteItemImageForWorkspace(ctx, image, workspace); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM annotation_line_reviews WHERE item_image_id=?", image).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatal("line reviews survived parent deletion")
			}
			if violations, err := store.AuditRelationshipIntegrity(ctx, pool); err != nil || len(violations) != 0 {
				t.Fatalf("integrity after delete: %v %v", violations, err)
			}
		})
	}
}
