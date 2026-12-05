package hocr

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var groundingHeader = regexp.MustCompile(`(?m)^!\[([a-z_+]+)\]\(([0-9]+),\s*([0-9]+),\s*([0-9]+),\s*([0-9]+)\)\s*$`)

type groundingBlock struct {
	label, text    string
	x1, y1, x2, y2 int
}

func groundingBlocks(response string) ([]groundingBlock, error) {
	matches := groundingHeader.FindAllStringSubmatchIndex(response, -1)
	if len(matches) == 0 || strings.TrimSpace(response[:matches[0][0]]) != "" {
		return nil, errors.New("invalid grounded OCR response")
	}
	blocks := make([]groundingBlock, 0, len(matches))
	for i, m := range matches {
		end := len(response)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		n := [4]int{}
		for j := range n {
			v, err := strconv.Atoi(response[m[4+j*2]:m[5+j*2]])
			if err != nil || v > 1000 {
				return nil, errors.New("invalid grounding coordinates")
			}
			n[j] = v
		}
		if n[0] >= n[2] || n[1] >= n[3] {
			return nil, errors.New("invalid grounding box")
		}
		blocks = append(blocks, groundingBlock{label: response[m[2]:m[3]], text: strings.TrimSpace(response[m[1]:end]), x1: n[0], y1: n[1], x2: n[2], y2: n[3]})
	}
	return blocks, nil
}

// GroundedPageLines associates block text only when its physical lines can be
// matched unambiguously to the supplied line boxes. Ambiguity fails closed.
func GroundedPageLines(response string, width, height int, boxes []PageLineBox) ([]PageLineText, error) {
	if _, err := PageLineTask(width, height, boxes); err != nil {
		return nil, err
	}
	blocks, err := groundingBlocks(response)
	if err != nil {
		return nil, err
	}
	result := make([]PageLineText, 0, len(boxes))
	seen := make(map[int]bool, len(boxes))
	for _, block := range blocks {
		label := strings.TrimSuffix(block.label, "+")
		if label == "image" || label == "chart" || label == "header_image" || label == "footer_image" {
			continue
		}
		var contained []PageLineBox
		for _, line := range boxes {
			b := line.Box
			cx := (2*b[0] + b[2]) * 1000 / (2 * width)
			cy := (2*b[1] + b[3]) * 1000 / (2 * height)
			if cx >= block.x1 && cx <= block.x2 && cy >= block.y1 && cy <= block.y2 {
				contained = append(contained, line)
			}
		}
		if len(contained) == 0 {
			continue
		}
		sort.Slice(contained, func(i, j int) bool { return contained[i].Box[1] < contained[j].Box[1] })
		for i := 1; i < len(contained); i++ {
			if contained[i].Box[1] < contained[i-1].Box[1]+contained[i-1].Box[3] {
				return nil, errors.New("ambiguous grounded line order")
			}
		}
		var textLines []string
		for _, line := range strings.Split(block.text, "\n") {
			if text := strings.TrimSpace(line); text != "" {
				textLines = append(textLines, text)
			}
		}
		if len(textLines) != len(contained) {
			return nil, errors.New("grounded block does not preserve physical lines")
		}
		for i, line := range contained {
			if seen[line.ID] {
				return nil, errors.New("overlapping grounded blocks")
			}
			seen[line.ID] = true
			text := textLines[i]
			result = append(result, PageLineText{ID: line.ID, Text: &text})
		}
	}
	if len(result) != len(boxes) {
		return nil, fmt.Errorf("grounded OCR matched %d of %d lines", len(result), len(boxes))
	}
	return result, nil
}

// GroundedText returns text blocks for explicitly selected line corrections.
func GroundedText(response string) (string, error) {
	blocks, err := groundingBlocks(response)
	if err != nil {
		return "", err
	}
	var texts []string
	for _, block := range blocks {
		if block.label != "image" && block.label != "chart" && block.text != "" {
			texts = append(texts, block.text)
		}
	}
	return strings.Join(texts, "\n"), nil
}
