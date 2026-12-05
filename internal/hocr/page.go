package hocr

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// PageLineBox identifies one line using original-image pixel coordinates.
type PageLineBox struct {
	ID  int    `json:"id"`
	Box [4]int `json:"xywh"`
}

// PageLineText associates recognized text with a supplied line ID.
type PageLineText struct {
	ID   int     `json:"id"`
	Text *string `json:"text"`
}

// PageLineTask asks for compact assignments without repeating page geometry.
func PageLineTask(width, height int, boxes []PageLineBox) (string, error) {
	if width <= 0 || height <= 0 || len(boxes) == 0 {
		return "", errors.New("page transcription requires bounded lines")
	}
	for i, line := range boxes {
		b := line.Box
		if line.ID != i+1 || b[0] < 0 || b[1] < 0 || b[2] <= 0 || b[3] <= 0 || b[2] > width || b[3] > height || b[0] > width-b[2] || b[1] > height-b[3] {
			return "", errors.New("invalid page transcription geometry")
		}
	}
	data, err := json.Marshal(boxes)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`%s Transcribe each specified line from this document page. Use the full page for context, but assign only text inside each line box to its ID. Coordinates are original-image pixels [x,y,width,height]; the original page is %d by %d pixels. Return exactly one entry for every supplied ID, including empty text for an illegible or empty line. Never merge lines or invent IDs. Return only JSON in this form: {"lines":[{"id":1,"text":"transcription"}]}. Do not return coordinates, commentary or Markdown.
Line boxes: %s`, DiplomaticTranscriptionInstructions, width, height, data), nil
}

// PageLineTexts validates every assignment before callers apply any result.
func PageLineTexts(response string, count int) ([]PageLineText, error) {
	invalid := errors.New("page transcription returned invalid line assignments")
	response = strings.TrimSpace(response)
	if strings.HasPrefix(response, "```json\n") && strings.HasSuffix(response, "```") {
		response = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(response, "```json\n"), "```"))
	}
	var result struct {
		Lines []PageLineText `json:"lines"`
	}
	decoder := json.NewDecoder(strings.NewReader(response))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, invalid
	}
	if err := decoder.Decode(new(any)); err != io.EOF || len(result.Lines) != count {
		return nil, invalid
	}
	seen := make(map[int]bool, count)
	for _, line := range result.Lines {
		if line.ID < 1 || line.ID > count || seen[line.ID] || line.Text == nil {
			return nil, invalid
		}
		seen[line.ID] = true
	}
	return result.Lines, nil
}
