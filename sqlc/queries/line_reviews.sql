-- name: ListLineReviews :many
SELECT annotation_hash, fingerprint FROM annotation_line_reviews
WHERE workspace_id = ? AND item_image_id = ?;

-- name: UpsertLineReview :exec
INSERT INTO annotation_line_reviews (workspace_id, item_image_id, annotation_hash, fingerprint)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE fingerprint = VALUES(fingerprint);

-- name: DeleteLineReview :exec
DELETE FROM annotation_line_reviews WHERE workspace_id = ? AND item_image_id = ? AND annotation_hash = ?;
