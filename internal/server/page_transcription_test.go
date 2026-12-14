package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/scribe/internal/auth"
	"github.com/lehigh-university-libraries/scribe/internal/config"
	"github.com/lehigh-university-libraries/scribe/internal/hocr"
	"github.com/lehigh-university-libraries/scribe/internal/models"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func pageTranscriptionFixture() (store.ItemImage, []any) {
	img := store.ItemImage{ID: 7, Width: 100, Height: 100, CanvasURI: "https://example.org/canvas"}
	items := []any{
		transcriptionAnnotation("line-a", "line", "old first", img.CanvasURI, models.BBox{X1: 0, Y1: 0, X2: 100, Y2: 20}),
		transcriptionAnnotation("line-b", "line", "old second", img.CanvasURI, models.BBox{X1: 0, Y1: 30, X2: 100, Y2: 50}),
	}
	return img, items
}

func TestPageTranscriptionAssignmentsPreserveCanonicalGeometryAndMetadata(t *testing.T) {
	img, items := pageTranscriptionFixture()
	anno := items[0].(map[string]any)
	anno["body"] = map[string]any{"type": "TextualBody", "id": "https://example.org/old-body", "value": "old first", "language": "la", "custom": map[string]any{"keep": true}}
	anno["custom"] = map[string]any{"keep": true}
	original, _ := json.Marshal(items)
	boxes, err := pageLineBoxes(img, items)
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := hocr.PageLineTask(int(img.Width), int(img.Height), boxes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `"xywh":[0,30,100,20]`) || strings.Contains(prompt, "old first") || strings.Contains(prompt, "https://example.org/old-body") {
		t.Fatalf("unexpected prompt: %s", prompt)
	}
	result, err := pageLineAssignments(`{"lines":[{"id":2,"text":"second [?]"},{"id":1,"text":"café ſ"}]}`, items, hocr.PageLineTexts)
	if err != nil {
		t.Fatal(err)
	}
	var updated map[string]any
	if err = json.Unmarshal([]byte(result["line-a"]), &updated); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated["target"], anno["target"]) || !reflect.DeepEqual(updated["custom"], anno["custom"]) {
		t.Fatal("geometry or extensions changed")
	}
	body := updated["body"].(map[string]any)
	if body["id"] != nil || body["value"] != "café ſ" || body["language"] != "la" || body["custom"] == nil {
		t.Fatalf("body=%+v", body)
	}
	after, _ := json.Marshal(items)
	if string(original) != string(after) {
		t.Fatal("input mutated")
	}
}

func TestPageTranscriptionRejectsMalformedAssignments(t *testing.T) {
	_, items := pageTranscriptionFixture()
	for _, response := range []string{
		`{"lines":[{"id":1,"text":"one"}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":1,"text":"duplicate"}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":3,"text":"unknown"}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":2}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":2,"text":null}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two","xywh":[0,0,1,1]}]}`,
		`{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"}]} {}`,
		`{"lines":[{"id":1,"text":"truncated`,
	} {
		result, err := pageLineAssignments(response, items, hocr.PageLineTexts)
		var permanent permanentTranscriptionError
		if result != nil || !errors.As(err, &permanent) {
			t.Fatalf("accepted invalid response %q: %v", response, err)
		}
	}
	result, err := pageLineAssignments("```json\n"+`{"lines":[{"id":1,"text":"one"},{"id":2,"text":""}]}`+"\n```", items, hocr.PageLineTexts)
	if err != nil || result["line-a"] == "" || result["line-b"] != "" {
		t.Fatalf("explicit empty line: %+v, %v", result, err)
	}
}

func TestPageTranscriptionFailureCategoriesAreSafe(t *testing.T) {
	_, items := pageTranscriptionFixture()
	for _, tc := range []struct{ response, want string }{
		{`private manuscript text`, "page transcription returned invalid json"},
		{`{"lines":[]}`, "page transcription returned an incorrect line count"},
		{`{"lines":[{"id":1,"text":"private"},{"id":1,"text":"private"}]}`, "page transcription returned invalid or duplicate line ids"},
		{`{"lines":[{"id":1,"text":"private"},{"id":2}]}`, "page transcription omitted line text"},
	} {
		_, err := pageLineAssignments(tc.response, items, hocr.PageLineTexts)
		if got := store.SafeTranscriptionFailureMessage(err); got != tc.want {
			t.Errorf("safe error = %q, want %q", got, tc.want)
		}
	}
}

func TestPageTranscriptionRejectsInvalidTargetsBeforeCallingProvider(t *testing.T) {
	for _, kind := range []string{"foreign canvas", "out of bounds", "duplicate IDs"} {
		t.Run(kind, func(t *testing.T) {
			img, items := pageTranscriptionFixture()
			switch kind {
			case "foreign canvas":
				img.CanvasURI = "https://foreign.example/canvas"
			case "out of bounds":
				img.Width = 50
			case "duplicate IDs":
				items[1].(map[string]any)["id"] = "line-a"
			}
			if _, err := pageLineBoxes(img, items); err == nil {
				t.Fatal("accepted invalid target")
			}
		})
	}
}

func TestPageTranscriptionFetchesAndRecognizesOnePage(t *testing.T) {
	img, items := pageTranscriptionFixture()
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) {
		return `{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"}]}`, nil
	}}
	fetches, cleanups := 0, 0
	h := &Handler{ocr: ocr, imageRegionFetcher: func(_ context.Context, _ string, x1, y1, x2, y2 int) (string, func(), error) {
		fetches++
		if x1 != 0 || y1 != 0 || x2 != 100 || y2 != 100 {
			t.Errorf("not full page: %d,%d,%d,%d", x1, y1, x2, y2)
		}
		return "fixture", func() { cleanups++ }, nil
	}}
	result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: "gemini"}, items, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 2 || ocr.calls.Load() != 1 || fetches != 1 || cleanups != 1 {
		t.Fatalf("results=%d calls=%d fetches=%d cleanups=%d", len(result), ocr.calls.Load(), fetches, cleanups)
	}
}

func TestGeminiJobTranscribesPageOnceAndResumesOnlyPendingLines(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprint(resume), func(t *testing.T) {
			// openTestDB intentionally skips this integration case without TEST_DSN.
			openTestDB(t)
			old := config.Get()
			cfg := old.Config
			cfg.Vault.Paths.ProviderSecrets = "scribe/test/provider-secrets/workspaces"
			config.Init(config.Runtime{Config: cfg})
			t.Cleanup(func() { config.Init(old) })
			response := `{"lines":[{"id":1,"text":"first"},{"id":2,"text":"second"}]}`
			if resume {
				response = `{"lines":[{"id":1,"text":"second"}]}`
			}
			ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return response, nil }}
			h, id := checkpointJobWithProvider(t, ocr, 1, 2, "gemini", "gemini-3.1-pro-preview")
			ctx := context.Background()
			job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
			if err != nil || job == nil {
				t.Fatalf("claim: %v", err)
			}
			h.providerSecrets = fixedProviderSecretResolver{secret: store.ProviderSecret{WorkspaceID: job.WorkspaceID, Provider: "gemini", Scope: "workspace", VaultPath: fmt.Sprintf("scribe/test/provider-secrets/workspaces/%d/gemini/test", job.WorkspaceID)}}
			h.vault = &countingProviderVault{}
			before, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
			if err != nil {
				t.Fatal(err)
			}
			var original map[string]any
			if err = json.Unmarshal([]byte(before.Payload), &original); err != nil {
				t.Fatal(err)
			}
			originalItems := original["items"].([]any)
			if resume {
				fence, err := job.Fence()
				if err != nil {
					t.Fatal(err)
				}
				if err = h.transcriptionJobs.SaveCheckpoint(ctx, fence, "", before.Payload); err != nil {
					t.Fatal(err)
				}
				line := originalItems[0].(map[string]any)
				line["body"] = textBodyWithValue(line["body"], "checkpoint first")
				data, err := json.Marshal(line)
				if err != nil {
					t.Fatal(err)
				}
				if err = h.transcriptionJobs.SaveCheckpoint(ctx, fence, annStringValue(line, "id"), string(data)); err != nil {
					t.Fatal(err)
				}
			}
			fetches := 0
			h.imageRegionFetcher = func(context.Context, string, int, int, int, int) (string, func(), error) {
				fetches++
				return "fixture", func() {}, nil
			}
			if err = h.processTranscriptionJob(ctx, job); err != nil {
				t.Fatal(err)
			}
			if ocr.calls.Load() != 1 || fetches != 1 {
				t.Fatalf("calls=%d fetches=%d", ocr.calls.Load(), fetches)
			}
			after, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Revision != before.Revision+1 || !strings.Contains(after.Payload, "second") {
				t.Fatalf("page=%+v", after)
			}
			if resume && !strings.Contains(after.Payload, "checkpoint first") {
				t.Fatal("completed checkpoint overwritten")
			}
			completed, err := h.transcriptionJobs.Get(ctx, id)
			if err != nil || completed.CompletedSegments != 2 || completed.FailedSegments != 0 || completed.Status != store.TranscriptionJobStatusCompleted {
				t.Fatalf("job=%+v err=%v", completed, err)
			}
		})
	}
}

func TestPageEnrichmentIsAtomicAndPreservesPageProperties(t *testing.T) {
	response := `{"lines":[{"id":1,"text":"first"},{"id":2,"text":""}]}`
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return response, nil }}
	h, id := checkpointJob(t, ocr, 1, 2)
	job, err := h.transcriptionJobs.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	h.auth = &auth.Manager{}
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{Authenticated: true, WorkspaceID: job.WorkspaceID})
	original, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	if err = json.Unmarshal([]byte(original.Payload), &page); err != nil {
		t.Fatal(err)
	}
	page["custom"] = map[string]any{"preserved": true}
	payload, _ := json.Marshal(page)
	if result, err := h.enrichAnnotationPage(ctx, job.ItemImageID, string(payload), store.Context{TranscriptionProvider: "ollama", TranscriptionModel: "glm-ocr:bf16"}); result != "" || !errors.Is(err, errEmptyAnnotationTranscription) {
		t.Fatalf("partial foreground result=%s err=%v", result, err)
	}
	response = `{"lines":[{"id":1,"text":"first"},{"id":2,"text":"second"}]}`
	result, err := h.enrichAnnotationPage(ctx, job.ItemImageID, string(payload), store.Context{TranscriptionProvider: "ollama", TranscriptionModel: "glm-ocr:bf16"})
	if err != nil {
		t.Fatal(err)
	}
	var updated map[string]any
	if err = json.Unmarshal([]byte(result), &updated); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated["custom"], page["custom"]) || updated["id"] != page["id"] || ocr.calls.Load() != 2 {
		t.Fatalf("page properties/call count: %s calls=%d", result, ocr.calls.Load())
	}
	canonical, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil || canonical.Payload != original.Payload || canonical.Revision != original.Revision {
		t.Fatalf("draft enrichment mutated canonical page: %v", err)
	}
}

func TestHostedOCRTranscribesEachLineCrop(t *testing.T) {
	for _, provider := range []string{"chandra", "lighton"} {
		t.Run(provider, func(t *testing.T) {
			img, items := pageTranscriptionFixture()
			ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
				if call == 2 {
					return "", hocr.ErrNoTranscription
				}
				return " first line ", nil
			}}
			var crops [][4]int
			cleanups := 0
			h := &Handler{ocr: ocr, imageRegionFetcher: func(_ context.Context, _ string, x1, y1, x2, y2 int) (string, func(), error) {
				crops = append(crops, [4]int{x1, y1, x2, y2})
				return "fixture", func() { cleanups++ }, nil
			}}
			result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: provider}, items, 3, nil)
			if err != nil {
				t.Fatal(err)
			}
			if want := [][4]int{{0, 0, 100, 20}, {0, 30, 100, 50}}; !reflect.DeepEqual(crops, want) || cleanups != 2 {
				t.Fatalf("crops=%v cleanups=%d", crops, cleanups)
			}
			if result["line-b"] != "" || !strings.Contains(result["line-a"], `"first line"`) {
				t.Fatalf("result=%v", result)
			}
		})
	}
}

func TestPageTranscriptionWithNoTextLeavesEveryLineEmpty(t *testing.T) {
	img, items := pageTranscriptionFixture()
	ocr := &checkpointOCR{transcribe: func(context.Context, int) (string, error) { return "", hocr.ErrNoTranscription }}
	h := &Handler{ocr: ocr, imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) {
		return "fixture", func() {}, nil
	}}
	result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: "gemini"}, items, 3, nil)
	if err != nil || !reflect.DeepEqual(result, map[string]string{"line-a": "", "line-b": ""}) {
		t.Fatalf("result=%v err=%v", result, err)
	}
}

func TestHostedOCRJobCommitsEachLineAndIsolatesFailures(t *testing.T) {
	// openTestDB intentionally skips this integration case without TEST_DSN.
	openTestDB(t)
	old := config.Get()
	cfg := old.Config
	cfg.LLM.Chandra.URL = "http://127.0.0.1:1"
	cfg.LLM.LineTranscribeConcurrency = 1
	config.Init(config.Runtime{Config: cfg})
	t.Cleanup(func() { config.Init(old) })
	ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
		if call == 2 {
			return "", fmt.Errorf("provider rejected: %w", hocr.ErrPermanentProviderRequest)
		}
		return fmt.Sprintf("crop %d", call), nil
	}}
	h, id := checkpointJobWithProvider(t, ocr, 1, 3, "chandra", "chandra2-bf16")
	ctx := context.Background()
	job, err := h.transcriptionJobs.ClaimPendingByID(ctx, id)
	if err != nil || job == nil {
		t.Fatalf("claim: %v", err)
	}
	if err = h.processTranscriptionJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	if ocr.calls.Load() != 3 {
		t.Fatalf("calls=%d; want one per line", ocr.calls.Load())
	}
	after, err := h.annotations.LoadPage(ctx, job.WorkspaceID, job.ItemImageID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after.Payload, "crop 1") || !strings.Contains(after.Payload, "original second") || !strings.Contains(after.Payload, "crop 3") {
		t.Fatalf("page=%s", after.Payload)
	}
	completed, err := h.transcriptionJobs.Get(ctx, id)
	if err != nil || completed.CompletedSegments != 2 || completed.FailedSegments != 1 || completed.Status != store.TranscriptionJobStatusCompleted {
		t.Fatalf("job=%+v err=%v", completed, err)
	}
}

func TestGLMPageTranscriptionUsesBoundedCrops(t *testing.T) {
	for _, count := range []int{2, 41} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			img, _ := pageTranscriptionFixture()
			img.Height = 200
			items := make([]any, count)
			for i := range items {
				items[i] = transcriptionAnnotation(fmt.Sprint(i), "line", "old", img.CanvasURI, models.BBox{X1: 5, Y1: i*3 + 2, X2: 90, Y2: i*3 + 4})
			}
			var crops [][4]int
			var want [][4]int
			sizes := []int{0, 1, 1}
			if count == 2 {
				want = [][4]int{{0, 0, 100, 200}, {5, 2, 90, 4}, {5, 5, 90, 7}}
			} else {
				want = [][4]int{{5, 2, 90, 121}, {5, 122, 90, 124}}
				sizes = []int{40, 1}
			}
			ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
				if call > len(sizes) {
					t.Fatalf("unexpected call %d", call)
				}
				if sizes[call-1] == 0 {
					return `{"lines":[`, nil
				}
				lines := make([]string, sizes[call-1])
				for i := range lines {
					lines[i] = fmt.Sprintf(`{"id":%d,"text":"call %d"}`, i+1, call)
				}
				return `{"lines":[` + strings.Join(lines, ",") + `]}`, nil
			}}
			h := &Handler{ocr: ocr, imageRegionFetcher: func(_ context.Context, _ string, x1, y1, x2, y2 int) (string, func(), error) {
				crops = append(crops, [4]int{x1, y1, x2, y2})
				return "fixture", func() {}, nil
			}}
			result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: "ollama", TranscriptionModel: "glm-ocr:bf16"}, items, 3, nil)
			if err != nil || len(result) != count || !reflect.DeepEqual(crops, want) {
				t.Fatalf("results=%d crops=%v want=%v err=%v", len(result), crops, want, err)
			}
			last := fmt.Sprint(count - 1)
			if !strings.Contains(result[last], fmt.Sprintf(`"value":"call %d"`, len(sizes))) {
				t.Fatalf("last line assignment = %q", result[last])
			}
		})
	}
}

func TestGLMPartialAssignmentsKeepOriginalIDs(t *testing.T) {
	img, items := pageTranscriptionFixture()
	for _, response := range []string{
		`{"lines":[{"id":2,"text":"second"}]}`,
		`{"lines":[{"id":2,"text":"second"},{"id":3,"text":"extra"}]}`,
		`{"lines":[{"id":1,"text":"x"},{"id":2,"text":"second"},{"id":1,"text":"y"}]}`,
	} {
		ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
			if call != 1 {
				t.Fatal("unexpected crop retry")
			}
			return response, nil
		}}
		h := &Handler{ocr: ocr, imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) {
			return "fixture", func() {}, nil
		}}
		result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: "ollama", TranscriptionModel: "glm-ocr:bf16"}, items, 3, nil)
		if err != nil || len(result) != 1 || !strings.Contains(result["line-b"], `"value":"second"`) {
			t.Fatalf("assignments=%v err=%v", result, err)
		}
	}
}

func TestGLMRetainsValidCropAfterMalformedCrop(t *testing.T) {
	img, items := pageTranscriptionFixture()
	ocr := &checkpointOCR{transcribe: func(_ context.Context, call int) (string, error) {
		if call < 3 {
			return `{"lines":[`, nil
		}
		return `{"lines":[{"id":1,"text":"second"}]}`, nil
	}}
	h := &Handler{ocr: ocr, imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) {
		return "fixture", func() {}, nil
	}}
	result, err := h.transcribePageLines(context.Background(), img, store.Context{TranscriptionProvider: "ollama", TranscriptionModel: "glm-ocr:bf16"}, items, 3, nil)
	if err != nil || len(result) != 1 || !strings.Contains(result["line-b"], `"value":"second"`) {
		t.Fatalf("assignments=%v err=%v", result, err)
	}
}
