package hocr

import (
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/lehigh-university-libraries/htr/pkg/providers"
	"github.com/lehigh-university-libraries/scribe/internal/worddetection"
)

type pageClient struct {
	t     *testing.T
	calls int
}

func (*pageClient) Name() string { return "page" }
func (c *pageClient) Extract(_ context.Context, r providers.Request) (providers.Result, error) {
	c.calls++
	if !strings.Contains(r.Prompt, `"xywh":[0,30,100,20]`) {
		c.t.Errorf("missing line boxes: %s", r.Prompt)
	}
	return providers.Result{Text: `{"lines":[{"id":2,"text":"second"},{"id":1,"text":"first"}]}`}, nil
}

func TestDirectImageTranscriptionUsesOnePageRequest(t *testing.T) {
	path := t.TempDir() + "/page.png"
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	client := &pageClient{t: t}
	service := NewService()
	words, err := service.transcribeLines(context.Background(), path, [][]worddetection.WordBox{
		{{X: 0, Y: 0, Width: 100, Height: 20}}, {{X: 0, Y: 30, Width: 100, Height: 20}},
	}, client, "openai", "gpt-4o")
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 || len(words) != 2 || words[0].Text != "second" || words[0].Y != 30 || words[1].Text != "first" || words[1].LineID != 0 {
		t.Fatalf("calls=%d words=%+v", client.calls, words)
	}
}

func TestPageLineTextsReportsSafeFailureCategories(t *testing.T) {
	tests := []struct {
		response string
		want     error
	}{
		{`not JSON`, ErrPageResponseJSON},
		{`{"lines":[{"id":1,"text":"one"}]}`, ErrPageResponseCount},
		{`{"lines":[{"id":1,"text":"one"},{"id":1,"text":"private"}]}`, ErrPageResponseIDs},
		{`{"lines":[{"id":1,"text":"one"},{"id":2}]}`, ErrPageResponseText},
	}
	for _, test := range tests {
		if _, err := PageLineTexts(test.response, 2); !errors.Is(err, test.want) {
			t.Fatalf("error=%v want=%v", err, test.want)
		}
	}
	if _, err := PageLineTexts("```\r\n"+`{"lines":[{"id":1,"text":"one"},{"id":2,"text":"two"}]}`+"\r\n```", 2); err != nil {
		t.Fatal(err)
	}
}
