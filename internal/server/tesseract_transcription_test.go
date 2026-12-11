package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lehigh-university-libraries/scribe/internal/hocr"
	"github.com/lehigh-university-libraries/scribe/internal/models"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

func TestTesseractLanguageUsesInstalledPacks(t *testing.T) {
	installed := map[string]bool{
		"eng": true, "fra": true, "deu": true, "nor": true,
		"chi_sim": true, "chi_tra": true, "osd": true, "equ": true,
	}
	for code, want := range map[string]string{
		"eng": "eng", "fra": "fra", "DEU": "deu", "nob": "nor",
		"zho": "chi_sim+chi_tra", "cmn": "chi_sim+chi_tra",
		"unknown": "eng", "mixed": "eng", "amh": "eng",
		"osd": "eng", "equ": "eng", "eng+fra": "eng", "../../eng": "eng",
	} {
		if got := tesseractLanguage(code, func(pack string) bool { return installed[pack] }); got != want {
			t.Errorf("language %q = %q, want %q", code, got, want)
		}
	}
}

func TestTesseractTimeoutScalesWithPageArea(t *testing.T) {
	for _, test := range []struct {
		width, height uint32
		want          time.Duration
	}{
		{width: 1000, height: 1000, want: tesseractMinTimeout},
		{width: 3966, height: 5510, want: 22 * tesseractTimeoutPerMegapixel},
		{width: 20000, height: 20000, want: tesseractMaxTimeout},
	} {
		if got := tesseractTimeout(test.width, test.height); got != test.want {
			t.Errorf("tesseractTimeout(%d, %d) = %s, want %s", test.width, test.height, got, test.want)
		}
	}
}

func TestValidateTesseractPageAcceptsDenseNewspaperPages(t *testing.T) {
	img := store.ItemImage{Width: 3966, Height: 5510}
	page := func(width, height, lines int) hocr.Document {
		return hocr.Document{PageWidth: width, PageHeight: height, Lines: make([]models.HOCRLine, lines)}
	}
	// A six-column 1863 newspaper front page yields ~965 Tesseract lines, more
	// than the provider-oriented transcription.max_segments_per_job ceiling.
	if err := validateTesseractPage(page(3966, 5510, 965), img); err != nil {
		t.Fatalf("validateTesseractPage(965 lines) = %v, want nil", err)
	}
	for name, test := range map[string]struct {
		doc  hocr.Document
		want string
	}{
		"geometry":   {doc: page(1983, 2755, 10), want: "tesseract page geometry does not match image"},
		"line limit": {doc: page(3966, 5510, maxLocalRecognitionLines+1), want: "tesseract page exceeds line limit"},
	} {
		err := validateTesseractPage(test.doc, img)
		var permanent permanentTranscriptionError
		if got := store.SafeTranscriptionFailureMessage(err); got != test.want || !errors.As(err, &permanent) {
			t.Errorf("%s: failure %q (permanent=%t), want permanent %q", name, got, errors.As(err, &permanent), test.want)
		}
	}
}

func TestReadTesseractPageReportsSpecificFailures(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeFakeTesseract := func(script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "tesseract"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil { // #nosec G306 -- test executable.
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name    string
		script  string
		timeout time.Duration
		cancel  bool
		want    string
	}{
		{name: "nonzero exit", script: "echo private stderr >&2; exit 1", timeout: time.Minute, want: "tesseract ocr exited with an error"},
		{name: "invalid hocr", script: "echo not-hocr", timeout: time.Minute, want: "tesseract ocr output is invalid"},
		{name: "own timeout", script: "exec sleep 5", timeout: 50 * time.Millisecond, want: "tesseract ocr timed out"},
		{name: "job canceled", script: "exec sleep 5", timeout: time.Minute, cancel: true, want: "transcription attempt was interrupted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			writeFakeTesseract(test.script)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				time.AfterFunc(50*time.Millisecond, cancel)
			}
			_, err := readTesseractPage(ctx, filepath.Join(dir, "page.jpg"), "eng", test.timeout)
			if got := store.SafeTranscriptionFailureMessage(err); got != test.want {
				t.Fatalf("failure = %q (err %v), want %q", got, err, test.want)
			}
		})
	}
}

func TestRecognizeTesseractJobPageScalesWordConfidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	const page = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><body>
<div class='ocr_page' id='page_1' title='bbox 0 0 400 200'>
<span class='ocr_line' id='line_1_1' title='bbox 10 10 300 40'>
<span class='ocrx_word' id='word_1_1' title='bbox 10 10 120 40; x_wconf 96'>Saturday,</span>
<span class='ocrx_word' id='word_1_2' title='bbox 130 10 300 40; x_wconf 41'>September</span>
</span></div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "page.hocr"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat '" + filepath.Join(dir, "page.hocr") + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "tesseract"), []byte(script), 0o700); err != nil { // #nosec G306 -- test executable.
		t.Fatal(err)
	}
	h := &Handler{imageRegionFetcher: func(context.Context, string, int, int, int, int) (string, func(), error) {
		return filepath.Join(dir, "page.jpg"), func() {}, nil
	}}
	img := store.ItemImage{ID: 1, Width: 400, Height: 200, CanvasURI: "https://example.test/canvas/1"}
	items, err := h.recognizeTesseractJobPage(context.Background(), &store.TranscriptionJob{ID: 1, WorkspaceID: 1}, store.Context{ID: 1}, img)
	if err != nil {
		t.Fatalf("recognizeTesseractJobPage() error = %v; hOCR x_wconf 0-100 must scale to ocrpage 0-1", err)
	}
	if len(items) == 0 {
		t.Fatal("recognizeTesseractJobPage() returned no annotations")
	}
}
