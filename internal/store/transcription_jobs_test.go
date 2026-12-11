package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lehigh-university-libraries/scribe/internal/db"
)

func TestItemImageIDFromSubject(t *testing.T) {
	for _, subject := range []string{
		"item-images/123",
		"item-images/123/annotations/line-1",
		"  item-images/123/annotations/line-1  ",
	} {
		got, ok := itemImageIDFromSubject(subject)
		if !ok || got != 123 {
			t.Fatalf("itemImageIDFromSubject(%q) = %d/%v, want 123/true", subject, got, ok)
		}
	}

	for _, subject := range []string{
		"",
		"items/123",
		"item-images/",
		"item-images//annotations/line-1",
		"item-images/not-a-number",
		"item-images/123x/annotations/line-1",
		"item-images/0",
	} {
		t.Run(subject, func(t *testing.T) {
			if got, ok := itemImageIDFromSubject(subject); ok || got != 0 {
				t.Fatalf("itemImageIDFromSubject(%q) = %d/%v, want 0/false", subject, got, ok)
			}
		})
	}
}

func TestExternalRequestRetryBudgetIsBounded(t *testing.T) {
	t.Parallel()

	failed := db.SelectExternalRequestForUpdateManualRow{
		Status:       db.ExternalRequestsStatusFailed,
		AttemptCount: 3,
		MaxAttempts:  3,
	}
	if !failedExternalRequestExhausted(failed) {
		t.Fatal("failed request at max_attempts was considered retryable")
	}
	failed.AttemptCount = 2
	if failedExternalRequestExhausted(failed) {
		t.Fatal("failed request below max_attempts was considered exhausted")
	}

	running := db.SelectExternalRequestForUpdateManualRow{
		Status:       db.ExternalRequestsStatusInProgress,
		AttemptCount: 3,
		MaxAttempts:  3,
		LeaseUntil:   sql.NullTime{Time: time.Now().UTC().Add(-time.Minute), Valid: true},
	}
	if !exhaustedExternalRequest(running) {
		t.Fatal("expired in-progress request at max_attempts was not exhausted")
	}
}

func TestSafeTranscriptionFailureMessageRedactsDetectorDiagnostics(t *testing.T) {
	t.Parallel()

	const secret = "PRIVATE_DOCUMENT_TEXT_AND_PROVIDER_OUTPUT"
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "kraken", err: fmt.Errorf("kraken segment failed: exit status 1; output: %s", secret)},
		{name: "tesseract", err: fmt.Errorf("tesseract provider failed on word %s", secret)},
	} {
		t.Run(test.name, func(t *testing.T) {
			safe := SafeTranscriptionFailureMessage(test.err)
			if strings.Contains(safe, secret) || len(safe) > maxDurableFailureMessageBytes {
				t.Fatalf("SafeTranscriptionFailureMessage() = %q; want bounded categorical failure", safe)
			}
			if safe != "transcription attempt failed" && safe != "transcription provider request failed" {
				t.Fatalf("SafeTranscriptionFailureMessage() = %q; want known category", safe)
			}
		})
	}
}

func TestSafeTranscriptionFailureMessagePreservesMissingWorkspaceCredentialAction(t *testing.T) {
	t.Parallel()
	const want = "workspace provider credential is not configured"
	if got := SafeTranscriptionFailureMessage(fmt.Errorf("prepare Gemini request: %s", want)); got != want {
		t.Fatalf("SafeTranscriptionFailureMessage() = %q; want %q", got, want)
	}
}

func TestSafeTranscriptionFailureMessageNamesTesseractStep(t *testing.T) {
	t.Parallel()
	for _, want := range safeTesseractFailures {
		for _, err := range []error{errors.New(want), fmt.Errorf("process job: %w", errors.New(want))} {
			if got := SafeTranscriptionFailureMessage(err); got != want {
				t.Errorf("SafeTranscriptionFailureMessage(%q) = %q; want %q", err, got, want)
			}
		}
	}
	const secret = "PRIVATE_IIIF_URL"
	if got := SafeTranscriptionFailureMessage(fmt.Errorf("fetch image for Tesseract OCR: status 404 %s", secret)); got != "tesseract image fetch failed" {
		t.Errorf("image fetch failure = %q; want tesseract image fetch failed", got)
	}
	if got := SafeTranscriptionFailureMessage(fmt.Errorf("fetch image for Tesseract OCR: %w", context.Canceled)); got != "transcription attempt was interrupted" {
		t.Errorf("canceled image fetch = %q; want interrupted", got)
	}
	if got := SafeTranscriptionFailureMessage(fmt.Errorf("%s tesseract ocr timed out extra", secret)); got == "tesseract ocr timed out" {
		t.Errorf("non-suffix match %q must not be reported as a fixed Tesseract failure", got)
	}
}
