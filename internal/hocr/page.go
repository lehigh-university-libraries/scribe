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
	return fmt.Sprintf(`%s Transcribe each specified line from this document image. Use the supplied image for context, but assign only text inside each line box to its ID. Coordinates are supplied-image pixels [x,y,width,height]; the image is %d by %d pixels. Return exactly one entry for every supplied ID, including empty text for an illegible or empty line. Never merge lines or invent IDs. Return only JSON in this form: {"lines":[{"id":1,"text":"transcription"}]}. Do not return coordinates, commentary or Markdown.
Line boxes: %s`, DiplomaticTranscriptionInstructions, width, height, data), nil
}

var (
	ErrPageResponseJSON  = errors.New("page transcription returned invalid JSON")
	ErrPageResponseCount = errors.New("page transcription returned an incorrect line count")
	ErrPageResponseIDs   = errors.New("page transcription returned invalid or duplicate line IDs")
	ErrPageResponseText  = errors.New("page transcription omitted line text")
)

// PageLineTexts validates every assignment before callers apply any result.
func PageLineTexts(response string, count int) ([]PageLineText, error) {
	return decodePageLines(response, count, false)
}

// GLMPageLineTexts keeps only unambiguous assignments to known line boxes.
func GLMPageLineTexts(response string, count int) ([]PageLineText, error) {
	return decodePageLines(response, count, true)
}

func decodePageLines(response string, count int, partial bool) ([]PageLineText, error) {
	response = strings.TrimSpace(response)
	if strings.HasPrefix(response, "```") && strings.HasSuffix(response, "```") {
		start := strings.IndexByte(response, '\n')
		if start >= 0 && (strings.TrimSpace(response[3:start]) == "" || strings.EqualFold(strings.TrimSpace(response[3:start]), "json")) {
			response = strings.TrimSpace(strings.TrimSuffix(response[start+1:], "```"))
		}
	}
	var result struct {
		Lines []PageLineText `json:"lines"`
	}
	decoder := json.NewDecoder(strings.NewReader(response))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, ErrPageResponseJSON
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, ErrPageResponseJSON
	}
	if partial {
		byID := make(map[int]*string, count)
		for _, line := range result.Lines {
			if line.ID < 1 || line.ID > count {
				continue
			}
			if _, duplicate := byID[line.ID]; duplicate {
				byID[line.ID] = nil
				continue
			}
			byID[line.ID] = line.Text
		}
		lines := make([]PageLineText, 0, count)
		for id := 1; id <= count; id++ {
			if text := byID[id]; text != nil {
				lines = append(lines, PageLineText{ID: id, Text: text})
			}
		}
		if len(lines) == 0 {
			return nil, ErrPageResponseCount
		}
		return lines, nil
	}
	if len(result.Lines) != count {
		return nil, ErrPageResponseCount
	}
	seen := make(map[int]bool, count)
	for _, line := range result.Lines {
		if line.ID < 1 || line.ID > count || seen[line.ID] {
			return nil, ErrPageResponseIDs
		}
		if line.Text == nil {
			return nil, ErrPageResponseText
		}
		seen[line.ID] = true
	}
	return result.Lines, nil
}
