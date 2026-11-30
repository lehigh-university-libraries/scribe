package originmigration

import (
	"context"
	"database/sql"
	"io"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestJSONPreservesTextAndMatchesExactOrigin(t *testing.T) {
	raw := `{"id":"https://old.example/page","items":[{"id":"https://old.example/a","body":{"value":"https://old.example/text","label":{"id":["https://old.example/literal"]}},"target":{"source":"https://old.example/canvas","selector":{"value":"https://old.example/selector"}}}],"other":{"id":"https://old.example.evil/page"},"number":9007199254740993}`
	got, err := JSON(raw, "https://old.example", "https://new.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"https://new.example/page", "https://new.example/a", "https://new.example/canvas", "https://old.example/text", "https://old.example/literal", "https://old.example/selector", "https://old.example.evil/page", "9007199254740993"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s", want)
		}
	}
	again, err := JSON(got, "https://old.example", "https://new.example")
	if err != nil || again != got {
		t.Fatal("rewrite is not idempotent")
	}
	for _, bad := range []string{"", "https://old.example/", "https://old.example/path", "https://user@old.example", "https://old.example?q=x", "https://old.example?", "ftp://old.example"} {
		if ValidateOrigin(bad) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestMySQLRewriteDryRunApplyRollbackAndIdempotency(t *testing.T) {
	dsn := os.Getenv("TEST_DSN")
	if dsn == "" {
		t.Skip("TEST_DSN required")
	}
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := context.Background()
	// Connection-local temporary table uses Triplet's real schema without touching
	// the integration database's canonical pages.
	pool.SetMaxOpenConns(1)
	_, err = pool.ExecContext(ctx, `CREATE TEMPORARY TABLE iiif_presentation_resources (
 resource_key varchar(768) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
 body longblob NOT NULL, updated_at datetime(6) DEFAULT CURRENT_TIMESTAMP(6)) ENGINE=InnoDB`)
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"id":"https://old.example/presentation/v3/page","items":[{"id":"https://old.example/annotation","body":{"value":"https://old.example/text"}}]}`
	if _, err = pool.ExecContext(ctx, "INSERT INTO iiif_presentation_resources(resource_key,body) VALUES (?,?)", "page", raw); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		var body string
		if err := pool.QueryRowContext(ctx, "SELECT body FROM iiif_presentation_resources WHERE resource_key='page'").Scan(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	for attempt, dry := range []bool{true, false, false} {
		count, err := Rewrite(ctx, pool, "triplet", "https://old.example", "https://new.example", dry, io.Discard, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if attempt == 2 {
			want = 0
		}
		if count != want {
			t.Fatalf("count=%d want=%d", count, want)
		}
		body := read()
		if dry && body != raw {
			t.Fatal("dry run persisted changes")
		}
		if !strings.Contains(body, "https://old.example/text") {
			t.Fatal("OCR text changed")
		}
	}
	if _, err = pool.ExecContext(ctx, "UPDATE iiif_presentation_resources SET body=? WHERE resource_key='page'", raw); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.ExecContext(ctx, "INSERT INTO iiif_presentation_resources(resource_key,body) VALUES ('invalid','invalid-json')"); err != nil {
		t.Fatal(err)
	}
	if _, err = Rewrite(ctx, pool, "triplet", "https://old.example", "https://new.example", false, io.Discard, nil); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	if read() != raw {
		t.Fatal("failed migration was not rolled back")
	}
}

func TestCloudEventReferencesPreserveLiteralMetadata(t *testing.T) {
	raw := `{"id":"event-1","source":"https://old.example","subject":"https://old.example/event","data":{"annotationId":"https://old.example/annotation","annotationPageId":"https://old.example/page","canvasUri":"https://old.example/canvas","publicUrl":"https://old.example/page","metadata":{"publicUrl":"https://old.example/literal"},"text":"https://old.example/transcript"}}`
	got, err := JSON(raw, "https://old.example", "https://new.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"https://new.example/event", "https://new.example/annotation", "https://new.example/page", "https://new.example/canvas", "https://old.example/literal", "https://old.example/transcript"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s", want)
		}
	}
}
