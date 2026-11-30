package store

import (
	"context"
	"database/sql"
	"encoding/json"

	db "github.com/lehigh-university-libraries/scribe/internal/db"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/originmigration"
)

// RebuildOriginProjections rebuilds search from canonical pages inside the
// offline origin migration transaction. Export and metric readers derive from
// these pages at read time; OCR text and revision numbers do not change.
func RebuildOriginProjections(ctx context.Context, tx *sql.Tx, from, to string) error {
	rows, err := tx.QueryContext(ctx, "SELECT workspace_id, item_image_id, canvas_uri, payload FROM annotation_pages")
	if err != nil {
		return err
	}
	var pages []AnnotationPage
	for rows.Next() {
		var p AnnotationPage
		if err := rows.Scan(&p.WorkspaceID, &p.ItemImageID, &p.CanvasURI, &p.Payload); err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	queries := db.New(tx)
	for _, p := range pages {
		if err := relocateLineReviews(ctx, tx, p, from, to); err != nil {
			return err
		}
		entries, err := annotationIndexEntries(p)
		if err != nil {
			return err
		}
		if err := queries.ReplaceAnnotationIndex(ctx, p.WorkspaceID, p.ItemImageID, indexEntriesToRows(entries)); err != nil {
			return err
		}
	}
	return rebuildStorageQuotaUsage(ctx, tx)
}

// The old search rows still hold the pre-migration line IDs and fingerprints.
// Preserve only reviews that matched that exact line before relocating it.
func relocateLineReviews(ctx context.Context, tx *sql.Tx, page AnnotationPage, from, to string) error {
	rows, err := db.New(tx).SearchAnnotationIndex(ctx, page.WorkspaceID, page.ItemImageID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var old map[string]any
		if err := iiif.DecodeJSON([]byte(row.Payload), &old); err != nil {
			return err
		}
		if old["textGranularity"] != "line" {
			continue
		}
		next, err := originmigration.JSON(row.Payload, from, to)
		if err != nil {
			return err
		}
		if next == row.Payload {
			continue
		}
		var annotation map[string]any
		if err := iiif.DecodeJSON([]byte(next), &annotation); err != nil {
			return err
		}
		encodedOld, err := json.Marshal(old)
		if err != nil {
			return err
		}
		encodedNew, err := json.Marshal(annotation)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE annotation_line_reviews SET annotation_hash=?, fingerprint=?
    WHERE workspace_id=? AND item_image_id=? AND annotation_hash=? AND fingerprint=?`,
			reviewHash([]byte(stringProperty(annotation, "id"))), reviewHash(encodedNew),
			page.WorkspaceID, page.ItemImageID, reviewHash([]byte(row.ID)), reviewHash(encodedOld)); err != nil {
			return err
		}
	}
	return nil
}
