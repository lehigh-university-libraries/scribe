package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/classification"
	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/iiif"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestRecommendedClassificationContext(t *testing.T) {
	for _, tc := range []struct{ material, layout, guess, catalog, want string }{
		{"manuscript", "multi_column", "lat", "", "Medieval manuscripts + LightOnOCR"},
		{"manuscript", "multi_column", "lat", "eng", "Letters + Gemini Pro"},
		{"manuscript", "multi_column", "eng", "LAT", "Medieval manuscripts + LightOnOCR"},
		{"manuscript", "multi_column", "unknown", "", "Letters + Gemini Pro"},
		{"printed", "simple", "eng", "", "Printed text + Tesseract"},
		{"printed", "multi_column", "eng", "", "Printed text + Tesseract"},
		{"unknown", "multi_column", "unknown", "", ""},
	} {
		page := classification.Page{Material: tc.material, Layout: tc.layout, Language: tc.guess}
		if got := recommendedClassificationContext(page, tc.catalog); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc, got, tc.want)
		}
	}
}

func TestClassificationIsStoredInCanonicalAnnotationPage(t *testing.T) {
	identity := iiif.PageIdentity{PublicBaseURL: "https://scribe.example", ItemImageID: 12, CanvasURI: "https://example.org/canvas/1"}
	raw, err := iiif.NewAnnotationPage(identity, []any{})
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	evidence := &store.PageClassification{Material: "manuscript", Layout: "simple", Language: "lat", Model: "test", Prompt: "classify"}
	recordPageClassification(page, evidence, "transcribe")
	raw, err = json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = iiif.NormalizeAnnotationPage(raw, identity)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"scribeClassification"`)) || !bytes.Contains(raw, []byte(`"transcription_instructions":"transcribe"`)) {
		t.Fatalf("missing classification: %s", raw)
	}
}

func TestAutomaticJobPinsClassificationAndExportsIt(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
		return `{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"}]}`, nil
	}}
	h, id := checkpointJob(t, ocr, 1, 2)
	job, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	h.contexts = store.NewContextStore(database)
	if _, err := h.contexts.CreateRuleForWorkspace(ctx, job.WorkspaceID, store.ContextSelectionRule{ContextID: *job.ContextID, Priority: 1, Conditions: []store.RuleCondition{{Field: "page.material", Operator: "eq", Value: "printed"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE transcription_jobs SET context_snapshot = JSON_SET(context_snapshot, '$.auto_route', true) WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	classifications := 0
	h.pageClassifier = func(context.Context, store.ItemImage, uint64) (classification.Page, providers.Result, error) {
		classifications++
		return classification.Page{Material: "printed", Layout: "simple", Language: "eng"}, providers.Result{EffectiveModel: "test-classifier"}, nil
	}
	if err := h.processQueuedTranscriptionJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	completed, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil || completed.Status != store.TranscriptionJobStatusCompleted || classifications != 1 {
		t.Fatalf("job=%+v classifications=%d err=%v", completed, classifications, err)
	}
	var snapshot store.Context
	if err := json.Unmarshal(completed.ContextSnapshot, &snapshot); err != nil || snapshot.AutoRoute || snapshot.Classification == nil || snapshot.Classification.Model != "test-classifier" {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	page, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.Payload, `"scribeClassification"`) || !strings.Contains(page.Payload, `Page classification: material printed`) {
		t.Fatalf("page=%s", page.Payload)
	}
	image, err := h.items.GetImage(ctx, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	content, _, _, err := renderCanonicalExportPage(canonicalExportPage{Page: page, Image: image}, "hocr")
	if err != nil || !strings.Contains(content, "tpme.application_parameters") || !strings.Contains(content, "test-classifier") {
		t.Fatalf("export=%s err=%v", content, err)
	}
}

func TestAutomaticJobReusesPinnedClassificationOnRetry(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
		if call == 1 {
			return "", errors.New("temporary provider failure")
		}
		return `{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"}]}`, nil
	}}
	h, id := checkpointJob(t, ocr, 1, 2)
	job, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	h.contexts = store.NewContextStore(database)
	if _, err := h.contexts.CreateRuleForWorkspace(ctx, job.WorkspaceID, store.ContextSelectionRule{ContextID: *job.ContextID, Priority: 1, Conditions: []store.RuleCondition{{Field: "page.material", Operator: "eq", Value: "printed"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE transcription_jobs SET context_snapshot = JSON_SET(context_snapshot, '$.auto_route', true) WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.pageClassifier = func(context.Context, store.ItemImage, uint64) (classification.Page, providers.Result, error) {
		calls++
		return classification.Page{Material: "printed", Layout: "simple", Language: "eng"}, providers.Result{EffectiveModel: "test"}, nil
	}
	if err := h.processQueuedTranscriptionJob(ctx, id); err == nil {
		t.Fatal("expected temporary failure")
	}
	if _, err := database.ExecContext(ctx, `UPDATE transcription_jobs SET retry_after = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := h.processQueuedTranscriptionJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("classification calls = %d, want one across retries", calls)
	}
}
