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
	doc, err := readTesseractPage(ctx, path, language)
	if h.providerCallAudits != nil {
		record := store.ProviderCallAudit{WorkspaceID: job.WorkspaceID, ItemImageID: &img.ID, ContextID: &pctx.ID, Provider: "tesseract", Model: language, Operation: "page_ocr", DurationMS: time.Since(started).Milliseconds()}
		if err != nil {
			record.ErrorMessage = "Tesseract page OCR failed"
		}
		_ = h.providerCallAudits.Create(ctx, record)
	}
	if err != nil {
		return nil, err
	}
	if doc.PageWidth != int(img.Width) || doc.PageHeight != int(img.Height) || len(doc.Lines) > transcriptionJobSegmentLimit() {
		return nil, permanentTranscriptionFailure("invalid Tesseract page geometry or line count")
	}
	lines := make([]ocrpage.Line, 0, len(doc.Lines))
	for _, src := range doc.Lines {
		line := ocrpage.Line{ID: src.ID, Box: ocrpage.Rect(src.BBox)}
		words := make([]string, 0, len(src.Words))
		for _, word := range src.Words {
			if text := strings.TrimSpace(word.Text); text != "" {
				words = append(words, text)
				line.Words = append(line.Words, ocrpage.Word{ID: word.ID, Box: ocrpage.Rect(word.BBox), Text: text, Confidence: word.Confidence})
			}
		}
		line.Text = strings.Join(words, " ")
		lines = append(lines, line)
	}
	scope := fmt.Sprintf("transcription-job-%d-recognition", job.ID)
	return pageAnnotations(scope, img.CanvasURI, ocrpage.FromLines(doc.PageWidth, doc.PageHeight, lines), ocrpage.LevelLine, ocrpage.LevelWord)
}

func readTesseractPage(ctx context.Context, path, language string) (hocr.Document, error) {
	const maxOutputBytes = 10 << 20
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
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
		return hocr.Document{}, errors.New("start Tesseract OCR failed")
	}
	data, readErr := io.ReadAll(io.LimitReader(output, maxOutputBytes+1))
	if readErr != nil || len(data) > maxOutputBytes {
		cancel()
		_ = cmd.Wait()
		return hocr.Document{}, errors.New("read bounded Tesseract output failed")
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return hocr.Document{}, ctx.Err()
		}
		return hocr.Document{}, errors.New("run Tesseract OCR failed")
	}
	return hocr.ParseDocument(string(data))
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
