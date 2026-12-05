-- name: CreateItemManual :exec
INSERT INTO items (
  id,
  user_id,
  workspace_id,
  name,
  document_type,
  source_type,
  source_url,
  source_manifest,
  metadata,
  external_reference_id,
  caller_idempotency_key
) VALUES (
  sqlc.arg(id),
  sqlc.arg(user_id),
  sqlc.arg(workspace_id),
  sqlc.arg(name),
  sqlc.narg(document_type),
  sqlc.arg(source_type),
  sqlc.narg(source_url),
  sqlc.narg(source_manifest),
  sqlc.narg(metadata),
  sqlc.arg(external_reference_id),
  sqlc.arg(caller_idempotency_key)
);

-- name: GetItemManual :one
SELECT
  id,
  user_id,
  workspace_id,
  name,
  document_type,
  source_type,
  source_url,
  source_manifest,
  COALESCE(metadata, JSON_OBJECT()) AS metadata,
  external_reference_id,
  caller_idempotency_key,
  created_at,
  updated_at
FROM items
WHERE id = sqlc.arg(id);

-- name: ListItemSummariesPageManual :many
SELECT
  items.id,
  items.name,
  CAST(CASE WHEN JSON_TYPE(JSON_EXTRACT(items.metadata, '$.title')) = 'STRING' THEN JSON_UNQUOTE(JSON_EXTRACT(items.metadata, '$.title')) ELSE '' END AS CHAR(512)) AS title,
  items.source_type,
  items.external_reference_id,
  items.created_at,
  items.updated_at
FROM items
WHERE items.workspace_id = sqlc.arg(workspace_id)
  AND (
    items.name LIKE sqlc.arg(filter_pattern) ESCAPE '!'
    OR items.id LIKE sqlc.arg(filter_pattern) ESCAPE '!'
    OR items.external_reference_id LIKE sqlc.arg(filter_pattern) ESCAPE '!'
    OR CAST(items.source_type AS CHAR) LIKE CAST(sqlc.arg(filter_pattern) AS CHAR) ESCAPE '!'
    OR JSON_SEARCH(CAST(items.metadata AS CHAR CHARACTER SET utf8mb4) COLLATE utf8mb4_unicode_ci, 'one', CAST(sqlc.arg(filter_json_pattern) AS CHAR CHARACTER SET utf8mb4), '!') IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM annotations a
      JOIN item_images image ON image.id = a.item_image_id AND image.workspace_id = a.workspace_id
      WHERE a.workspace_id = items.workspace_id AND image.item_id = items.id
        AND JSON_SEARCH(CAST(a.payload AS CHAR CHARACTER SET utf8mb4) COLLATE utf8mb4_unicode_ci, 'one', CAST(sqlc.arg(filter_json_pattern) AS CHAR CHARACTER SET utf8mb4), '!', '$.body.value', '$.body[*].value') IS NOT NULL
    )
  )
  AND (
    sqlc.narg(cursor_created_at) IS NULL
    OR items.created_at < sqlc.narg(cursor_created_at)
    OR (
      items.created_at = sqlc.narg(cursor_created_at)
      AND items.id < sqlc.arg(cursor_id)
    )
  )
ORDER BY items.created_at DESC, items.id DESC
LIMIT ?;

-- name: ListItemPreviewsForItemsPageManual :many
SELECT
  ranked.id,
  ranked.workspace_id,
  ranked.item_id,
  ranked.sequence,
  ranked.image_url,
  ranked.storage_bytes,
  ranked.canvas_uri,
  ranked.width,
  ranked.height,
  ranked.label,
  ranked.hocr_url,
  ranked.created_at,
  ranked.updated_at,
  ranked.image_count
FROM (
  SELECT
    ii.id,
    ii.workspace_id,
    ii.item_id,
    ii.sequence,
    ii.image_url,
    ii.storage_bytes,
    ii.canvas_uri,
    ii.width,
    ii.height,
    ii.label,
    ii.hocr_url,
    ii.created_at,
    ii.updated_at,
    CAST(COUNT(*) OVER (PARTITION BY ii.item_id) AS UNSIGNED) AS image_count,
    ROW_NUMBER() OVER (PARTITION BY ii.item_id ORDER BY ii.sequence ASC, ii.id ASC) AS image_rank
  FROM item_images ii
  JOIN (
    SELECT i.id
    FROM items i
    WHERE i.workspace_id = sqlc.arg(workspace_id)
      AND (
        i.name LIKE sqlc.arg(filter_pattern) ESCAPE '!'
        OR i.id LIKE sqlc.arg(filter_pattern) ESCAPE '!'
        OR i.external_reference_id LIKE sqlc.arg(filter_pattern) ESCAPE '!'
        OR CAST(i.source_type AS CHAR) LIKE CAST(sqlc.arg(filter_pattern) AS CHAR) ESCAPE '!'
        OR JSON_SEARCH(CAST(i.metadata AS CHAR CHARACTER SET utf8mb4) COLLATE utf8mb4_unicode_ci, 'one', CAST(sqlc.arg(filter_json_pattern) AS CHAR CHARACTER SET utf8mb4), '!') IS NOT NULL
        OR EXISTS (
          SELECT 1 FROM annotations a
          JOIN item_images image ON image.id = a.item_image_id AND image.workspace_id = a.workspace_id
          WHERE a.workspace_id = i.workspace_id AND image.item_id = i.id
            AND JSON_SEARCH(CAST(a.payload AS CHAR CHARACTER SET utf8mb4) COLLATE utf8mb4_unicode_ci, 'one', CAST(sqlc.arg(filter_json_pattern) AS CHAR CHARACTER SET utf8mb4), '!', '$.body.value', '$.body[*].value') IS NOT NULL
        )
      )
      AND (
        sqlc.narg(cursor_created_at) IS NULL
        OR i.created_at < sqlc.narg(cursor_created_at)
        OR (
          i.created_at = sqlc.narg(cursor_created_at)
          AND i.id < sqlc.arg(cursor_id)
        )
      )
    ORDER BY i.created_at DESC, i.id DESC
    LIMIT ?
  ) page ON page.id = ii.item_id
) ranked
WHERE ranked.image_rank = 1
ORDER BY ranked.item_id ASC;

-- name: UpdateItemMetadataManual :exec
UPDATE items
SET metadata = sqlc.narg(metadata)
WHERE id = sqlc.arg(id);

-- name: CreateItemImageManual :execresult
INSERT INTO item_images (
  workspace_id,
  item_id,
  sequence,
  image_url,
  storage_bytes,
  canvas_uri,
  width,
  height,
  label,
  hocr_url
) SELECT
  i.workspace_id,
  sqlc.arg(item_id),
  sqlc.arg(sequence),
  sqlc.arg(image_url),
  sqlc.arg(storage_bytes),
  sqlc.narg(canvas_uri),
  sqlc.narg(width),
  sqlc.narg(height),
  sqlc.narg(label),
  sqlc.narg(hocr_url)
FROM items i
WHERE i.id = sqlc.arg(item_id);

-- name: GetItemImageManual :one
SELECT
  id,
  workspace_id,
  item_id,
  sequence,
  image_url,
  storage_bytes,
  canvas_uri,
  width,
  height,
  label,
  hocr_url,
  created_at,
  updated_at
FROM item_images
WHERE id = sqlc.arg(id);

-- name: ListItemImagesManual :many
SELECT
  id,
  workspace_id,
  item_id,
  sequence,
  image_url,
  storage_bytes,
  canvas_uri,
  width,
  height,
  label,
  hocr_url,
  created_at,
  updated_at
FROM item_images
WHERE item_id = sqlc.arg(item_id)
ORDER BY sequence ASC;

-- name: CountItemImagesByURLManual :one
SELECT COUNT(*)
FROM item_images
WHERE image_url = sqlc.arg(image_url);

-- name: LockItemImageIDsByURL :many
SELECT id
FROM item_images
WHERE image_url = sqlc.arg(image_url)
ORDER BY id
FOR UPDATE;

-- name: UpdateItemImageCanvasURIManual :exec
UPDATE item_images
SET canvas_uri = sqlc.arg(canvas_uri)
WHERE id = sqlc.arg(id);

-- name: SetItemImageCanvasURIIfMissingManual :execrows
UPDATE item_images
SET canvas_uri = sqlc.arg(canvas_uri)
WHERE id = sqlc.arg(id)
  AND (canvas_uri IS NULL OR canvas_uri = '');

-- name: UpdateItemDocumentType :execresult
UPDATE items SET document_type = sqlc.narg(document_type)
WHERE id = sqlc.arg(item_id) AND workspace_id = sqlc.arg(workspace_id);
