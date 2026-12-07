package hocr

import (
	"errors"
	"regexp"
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

// GroundedText returns text blocks for explicitly selected line corrections.
func GroundedText(response string) (string, error) {
	// A single-line crop often comes back as plain text with no block header.
	if !groundingHeader.MatchString(response) {
		return strings.TrimSpace(response), nil
	}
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
