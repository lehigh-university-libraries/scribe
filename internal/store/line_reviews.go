package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/lehigh-university-libraries/scribe/internal/db"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
)

func reviewHash(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// Fingerprinting the complete line invalidates review after either text or
// geometry changes, while unrelated corrections retain their review markers.
func lineReviewFingerprints(payload string) (map[string]string, error) {
	var page map[string]any
	if err := iiif.DecodeJSON([]byte(payload), &page); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	items, _ := page["items"].([]any)
	for _, value := range items {
		annotation, _ := value.(map[string]any)
		id, _ := annotation["id"].(string)
		if id == "" || annotation["textGranularity"] != "line" {
			continue
		}
		encoded, err := json.Marshal(annotation)
		if err != nil {
			return nil, err
		}
		out[id] = reviewHash(encoded)
	}
	return out, nil
}

func (s *AnnotationStore) ReviewedLineIDs(ctx context.Context, page AnnotationPage) ([]string, error) {
	fingerprints, err := lineReviewFingerprints(page.Payload)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListLineReviews(ctx, db.ListLineReviewsParams{WorkspaceID: page.WorkspaceID, ItemImageID: page.ItemImageID})
	if err != nil {
		return nil, err
	}
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		stored[row.AnnotationHash] = row.Fingerprint
	}
	ids := make([]string, 0)
	for id, fingerprint := range fingerprints {
		if stored[reviewHash([]byte(id))] == fingerprint {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *AnnotationStore) SetLineReview(ctx context.Context, workspaceID, imageID, revision uint64, ids []string, reviewed bool) error {
	if len(ids) == 0 || len(ids) > 10000 {
		return fmt.Errorf("review requires 1..10000 line IDs")
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockStorageQuotaGuards(ctx, tx, workspaceID); err != nil {
		return err
	}
	q := s.q.WithTx(tx)
	if _, err := q.LockItemImageForUseManual(ctx, db.LockItemImageForUseManualParams{ID: imageID, WorkspaceID: workspaceID}); err != nil {
		return ErrAnnotationPageNotFound
	}
	page, err := q.LockAnnotationPageForPublication(ctx, db.LockAnnotationPageForPublicationParams{WorkspaceID: workspaceID, ItemImageID: imageID})
	if err != nil {
		return err
	}
	if page.Revision != revision {
		return ErrAnnotationRevisionConflict
	}
	before, err := itemImageDurableDatabaseBytes(ctx, q, workspaceID, imageID)
	if err != nil {
		return err
	}
	fingerprints, err := lineReviewFingerprints(page.Payload)
	if err != nil {
		return err
	}
	for _, id := range ids {
		fingerprint, exists := fingerprints[id]
		if !exists {
			return ErrAnnotationPageResource
		}
		if reviewed {
			err = q.UpsertLineReview(ctx, db.UpsertLineReviewParams{WorkspaceID: workspaceID, ItemImageID: imageID, AnnotationHash: reviewHash([]byte(id)), Fingerprint: fingerprint})
		} else {
			err = q.DeleteLineReview(ctx, db.DeleteLineReviewParams{WorkspaceID: workspaceID, ItemImageID: imageID, AnnotationHash: reviewHash([]byte(id))})
		}
		if err != nil {
			return err
		}
	}
	after, err := itemImageDurableDatabaseBytes(ctx, q, workspaceID, imageID)
	if err != nil {
		return err
	}
	if err := applyStorageQuotaUsedDeltaWithLimits(ctx, q, workspaceID, before, after, s.quota); err != nil {
		return err
	}
	return tx.Commit()
}
