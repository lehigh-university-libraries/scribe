-- Review markers are workflow metadata, never OCR Annotation bodies.
CREATE TABLE annotation_line_reviews (
  workspace_id BIGINT UNSIGNED NOT NULL,
  item_image_id BIGINT UNSIGNED NOT NULL,
  annotation_hash CHAR(64) CHARACTER SET ascii NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii NOT NULL,
  PRIMARY KEY (workspace_id, item_image_id, annotation_hash)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
