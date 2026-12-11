package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/lehigh-university-libraries/htr/pkg/ocrpage"
	"github.com/lehigh-university-libraries/scribe/internal/hocr"
	"github.com/lehigh-university-libraries/scribe/internal/store"
)

const (
	// maxLocalRecognitionLines bounds lines from on-host recognizers (Tesseract,
	// Kraken). They make no per-line provider calls, so the provider-oriented
	// transcription.max_segments_per_job ceiling would reject ordinary dense
	// print such as six-column newspapers (~1,000 lines). Canonical page
	// admission (iiif.MaxAnnotationsPerPage, MaxAnnotationPageBytes) still
	// bounds stored lines plus words.
	maxLocalRecognitionLines = 3000

	tesseractMinTimeout          = 2 * time.Minute
	tesseractMaxTimeout          = 10 * time.Minute
	tesseractTimeoutPerMegapixel = 15 * time.Second
)

// Tesseract failures carry fixed messages that
// store.SafeTranscriptionFailureMessage reports verbatim, so the job, attempt,
// audit, and worker log name the failed step without any subprocess output.
var (
	errTesseractTimedOut       = errors.New("tesseract ocr timed out")
	errTesseractFailed         = errors.New("tesseract ocr exited with an error")
	errTesseractOutputTooLarge = errors.New("tesseract ocr output exceeds limit")
	errTesseractOutputInvalid  = permanentTranscriptionFailure("tesseract ocr output is invalid")
	errTesseractGeometry       = permanentTranscriptionFailure("tesseract page geometry does not match image")
	errTesseractTooManyLines   = permanentTranscriptionFailure("tesseract page exceeds line limit")
)

func (h *Handler) recognizeTesseractJobPage(ctx context.Context, job *store.TranscriptionJob, pctx store.Context, img store.ItemImage) ([]any, error) {
	language := "eng"
	if pctx.TranscriptionModel == "auto" && pctx.Classification != nil {
		language = tesseractLanguage(pctx.Classification.Language, installedTesseractPack)
	}
	path, cleanup, err := h.regionFetcher()(ctx, img.ImageURL, 0, 0, int(img.Width), int(img.Height))
	if err != nil {
		return nil, fmt.Errorf("fetch image for Tesseract OCR: %w", err)
	}
	defer cleanup()
	started := time.Now()
	doc, err := readTesseractPage(ctx, path, language, tesseractTimeout(img.Width, img.Height))
	if err == nil {
		err = validateTesseractPage(doc, img)
	}
	if h.providerCallAudits != nil {
		record := store.ProviderCallAudit{WorkspaceID: job.WorkspaceID, ItemImageID: &img.ID, ContextID: &pctx.ID, Provider: "tesseract", Model: language, Operation: "page_ocr", DurationMS: time.Since(started).Milliseconds()}
		if err != nil {
			record.ErrorMessage = store.SafeTranscriptionFailureMessage(err)
		}
		// Record timeouts and interruptions too: the job context may already be
		// canceled here.
		_ = h.providerCallAudits.Create(context.WithoutCancel(ctx), record)
	}
	if err != nil {
		return nil, err
	}
	lines := make([]ocrpage.Line, 0, len(doc.Lines))
	for _, src := range doc.Lines {
		line := ocrpage.Line{ID: src.ID, Box: ocrpage.Rect(src.BBox)}
		words := make([]string, 0, len(src.Words))
		for _, word := range src.Words {
			if text := strings.TrimSpace(word.Text); text != "" {
				words = append(words, text)
				line.Words = append(line.Words, ocrpage.Word{ID: word.ID, Box: ocrpage.Rect(word.BBox), Text: text, Confidence: word.Confidence / 100}) // hOCR x_wconf is 0-100; ocrpage is 0-1.
			}
		}
		line.Text = strings.Join(words, " ")
		lines = append(lines, line)
	}
	scope := fmt.Sprintf("transcription-job-%d-recognition", job.ID)
	items, err := pageAnnotations(scope, img.CanvasURI, ocrpage.FromLines(doc.PageWidth, doc.PageHeight, lines), ocrpage.LevelLine, ocrpage.LevelWord)
	if err != nil {
		return nil, errTesseractOutputInvalid
	}
	return items, nil
}

func validateTesseractPage(doc hocr.Document, img store.ItemImage) error {
	if doc.PageWidth != int(img.Width) || doc.PageHeight != int(img.Height) {
		return errTesseractGeometry
	}
	if len(doc.Lines) > maxLocalRecognitionLines {
		return errTesseractTooManyLines
	}
	return nil
}

// tesseractTimeout scales with page area: a single-threaded pass over a dense
// 22-megapixel newspaper scan takes one to two minutes.
func tesseractTimeout(width, height uint32) time.Duration {
	const maxMegapixels = uint64(tesseractMaxTimeout / tesseractTimeoutPerMegapixel)
	megapixels := (uint64(width)*uint64(height) + 999_999) / 1_000_000
	if megapixels >= maxMegapixels {
		return tesseractMaxTimeout
	}
	return max(time.Duration(megapixels)*tesseractTimeoutPerMegapixel, tesseractMinTimeout)
}

func readTesseractPage(parent context.Context, path, language string, timeout time.Duration) (hocr.Document, error) {
	const maxOutputBytes = 10 << 20
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// The filename comes from the bounded image fetcher. OCR options and the
	// executable are fixed; the language is selected from installed packs.
	cmd := exec.CommandContext(ctx, "tesseract", path, "stdout", "-l", language, "--psm", "3", "hocr") // #nosec G204 -- fixed command and server-created input path.
	cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
	output, err := cmd.StdoutPipe()
	if err != nil {
		return hocr.Document{}, err
	}
	if err := cmd.Start(); err != nil {
		return hocr.Document{}, errTesseractFailed
	}
	data, readErr := io.ReadAll(io.LimitReader(output, maxOutputBytes+1))
	if readErr != nil || len(data) > maxOutputBytes {
		cancel()
		_ = cmd.Wait()
		switch {
		case parent.Err() != nil:
			return hocr.Document{}, parent.Err()
		case readErr == nil:
			return hocr.Document{}, errTesseractOutputTooLarge
		default:
			return hocr.Document{}, errTesseractFailed
		}
	}
	if err := cmd.Wait(); err != nil {
		switch {
		case parent.Err() != nil:
			return hocr.Document{}, parent.Err()
		case ctx.Err() != nil:
			return hocr.Document{}, errTesseractTimedOut
		default:
			return hocr.Document{}, errTesseractFailed
		}
	}
	doc, err := hocr.ParseDocument(string(data))
	if err != nil {
		return hocr.Document{}, errTesseractOutputInvalid
	}
	return doc, nil
}

var iso639TesseractLanguage = regexp.MustCompile(`^[a-z]{3}$`)

func installedTesseractPack(language string) bool {
	info, err := os.Stat(filepath.Join("/usr/share/tessdata", language+".traineddata"))
	return err == nil && info.Mode().IsRegular()
}

func tesseractLanguage(code string, installed func(string) bool) string {
	code = strings.ToLower(strings.TrimSpace(code))
	// The classifier describes language, so a Chinese code alone cannot
	// establish which orthography appears on the page.
	switch code {
	case "zho", "chi", "cmn", "yue", "lzh":
		var packs []string
		for _, pack := range []string{"chi_sim", "chi_tra"} {
			if installed(pack) {
				packs = append(packs, pack)
			}
		}
		if len(packs) != 0 {
			return strings.Join(packs, "+")
		}
	case "nob", "nno":
		code = "nor"
	case "zsm":
		code = "msa"
	case "fil":
		code = "tgl"
	}
	// OSD and equation models are auxiliary data packs, not languages.
	if code != "osd" && code != "equ" && iso639TesseractLanguage.MatchString(code) && installed(code) {
		return code
	}
	return "eng"
}
