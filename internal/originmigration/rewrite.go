// Package originmigration rewrites persisted IIIF references during an offline cutover.
package originmigration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/lehigh-university-libraries/scribe/internal/iiif"
)

// ValidateOrigin rejects paths, credentials, and ambiguous prefix inputs.
func ValidateOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.String() != origin {
		return fmt.Errorf("expected an explicit HTTP(S) origin without a path")
	}
	return nil
}

func reference(value, from, to string) string {
	if value == from {
		return to
	}
	if strings.HasPrefix(value, from) && len(value) > len(from) && strings.ContainsAny(value[len(from):len(from)+1], "/?#") {
		return to + value[len(from):]
	}
	return value
}

// JSON rewrites reference-bearing IIIF properties, preserving literal text and numbers.
func JSON(raw, from, to string) (string, error) {
	var doc any
	if err := iiif.DecodeJSON([]byte(raw), &doc); err != nil {
		return "", err
	}
	changed := walk(doc, "target", from, to)
	if !changed {
		return raw, nil
	}
	out, err := json.Marshal(doc)
	return string(out), err
}

func referenceProperty(key string) bool {
	switch key {
	case "id", "@id", "source", "target", "service", "homepage", "seeAlso", "rendering", "partOf", "within", "thumbnail", "logo", "start", "items", "annotations", "members", "subject", "annotationId", "annotationPageId", "canvasUri", "publicUrl":
		return true
	}
	return false
}

func walk(value any, key, from, to string) bool {
	// Language maps can use "id" (Indonesian); their values are literal text.
	switch key {
	case "label", "summary", "metadata", "value", "description", "title", "chars":
		return false
	}
	changed := false
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			if text, ok := child.(string); ok && referenceProperty(k) {
				next := reference(text, from, to)
				if next != text {
					v[k], changed = next, true
				}
			} else if walk(child, k, from, to) {
				changed = true
			}
		}
	case []any:
		for i, child := range v {
			if text, ok := child.(string); ok && referenceProperty(key) {
				next := reference(text, from, to)
				if next != text {
					v[i], changed = next, true
				}
			} else if walk(child, key, from, to) {
				changed = true
			}
		}
	}
	return changed
}

type table struct {
	name                        string
	keys, references, documents []string
}

var scribeTables = []table{
	{"event_outbox", []string{"id"}, []string{"subject"}, []string{"body_json"}},
	{"annotation_pages", []string{"workspace_id", "item_image_id"}, []string{"page_id", "canvas_uri"}, []string{"payload"}},
	{"published_annotation_pages", []string{"workspace_id", "item_image_id"}, []string{"page_id", "canvas_uri"}, []string{"payload"}},
	{"item_images", []string{"id"}, []string{"image_url", "canvas_uri", "hocr_url"}, nil},
	{"items", []string{"id"}, []string{"source_url"}, []string{"source_manifest"}},
	{"annotation_mirror_outbox", []string{"item_image_id"}, nil, []string{"payload"}},
	{"annotation_mirror_tombstones", []string{"item_image_id"}, nil, []string{"annotation_ids"}},
	{"ocr_runs", []string{"session_id"}, []string{"image_url"}, []string{"original_page"}},
	{"annotation_ground_truth", []string{"workspace_id", "item_image_id", "revision"}, []string{"image_url"}, []string{"payload", "original_page"}},
}

// Rewrite runs one transaction per database. dryRun rolls the transaction back.
// report receives only table names and row keys, never document bodies or credentials.
// rebuild runs within the Scribe transaction after references change.
func Rewrite(ctx context.Context, pool *sql.DB, database, from, to string, dryRun bool, report io.Writer, rebuild func(context.Context, *sql.Tx) error) (int, error) {
	if err := ValidateOrigin(from); err != nil {
		return 0, err
	}
	if err := ValidateOrigin(to); err != nil {
		return 0, err
	}
	tables := scribeTables
	switch database {
	case "scribe":
		if rebuild == nil {
			return 0, fmt.Errorf("scribe origin relocation requires a projection rebuild")
		}
	case "triplet":
		tables = []table{{"iiif_presentation_resources", []string{"resource_key"}, nil, []string{"body"}}}
	default:
		return 0, fmt.Errorf("database must be scribe or triplet")
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if database == "scribe" {
		var busy bool
		if err := tx.QueryRowContext(ctx, `SELECT
			EXISTS(SELECT 1 FROM transcription_jobs WHERE status IN ('pending','running')) OR
			EXISTS(SELECT 1 FROM transcription_job_attempts WHERE outcome = 'running')`).Scan(&busy); err != nil {
			return 0, err
		}
		if busy {
			return 0, fmt.Errorf("drain or cancel unfinished transcription work before rewriting origins")
		}
	}
	count := 0
	for _, spec := range tables {
		n, err := rewriteTable(ctx, tx, spec, from, to, report)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", spec.name, err)
		}
		count += n
	}
	if count > 0 && database == "scribe" {
		if err := rebuild(ctx, tx); err != nil {
			return 0, err
		}
	}
	if dryRun {
		return count, nil
	}
	return count, tx.Commit()
}

func rewriteTable(ctx context.Context, tx *sql.Tx, spec table, from, to string, report io.Writer) (int, error) {
	columns := append(append(append([]string{}, spec.keys...), spec.references...), spec.documents...)
	// All SQL identifiers come from the fixed table inventory above.
	// #nosec G202 -- static identifiers; row data uses placeholders.
	rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(columns, ",")+" FROM "+spec.name+" FOR UPDATE")
	if err != nil {
		return 0, err
	}
	// ponytail: offline cutover buffers one table; batch if restored data exceeds VM memory.
	var records [][]sql.NullString
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			rows.Close()
			return 0, err
		}
		records = append(records, values)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	count := 0
	for _, values := range records {
		var assignments, conditions []string
		var args []any
		for i := len(spec.keys); i < len(columns); i++ {
			if !values[i].Valid || values[i].String == "" {
				continue
			}
			old := values[i].String
			next := reference(old, from, to)
			if i >= len(spec.keys)+len(spec.references) {
				next, err = JSON(old, from, to)
				if err != nil {
					return 0, fmt.Errorf("invalid JSON in %s", columns[i])
				}
			}
			if old != next {
				assignments = append(assignments, columns[i]+" = ?")
				args = append(args, next)
			}
		}
		if len(assignments) == 0 {
			continue
		}
		for i, k := range spec.keys {
			conditions = append(conditions, k+" = ?")
			args = append(args, values[i].String)
		}
		// #nosec G202 -- static identifiers; row data uses placeholders.
		if _, err := tx.ExecContext(ctx, "UPDATE "+spec.name+" SET "+strings.Join(assignments, ",")+" WHERE "+strings.Join(conditions, " AND "), args...); err != nil {
			return 0, err
		}
		var key bytes.Buffer
		for i := range spec.keys {
			if i > 0 {
				key.WriteByte('/')
			}
			key.WriteString(values[i].String)
		}
		if _, err := fmt.Fprintf(report, "%s row %s\n", spec.name, key.String()); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}
