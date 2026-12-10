package hocr

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
)

// AddProvenance embeds the known original processing details using TPME terms.
// The source may have been edited or combined with other transcriptions since.
func AddProvenance(document, provider, model string) string {
	var b strings.Builder
	meta := func(name, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(value))
		fmt.Fprintf(&b, "<meta name='tpme.%s' content='%s' />\n", name, escaped.String())
	}
	meta("application_name", "Scribe")
	if strings.TrimSpace(model) != "" && !strings.EqualFold(strings.TrimSpace(model), "imported") && !strings.EqualFold(strings.TrimSpace(provider), "manifest") {
		meta("inference_model", model)
		if strings.TrimSpace(provider) != "" && !strings.EqualFold(strings.TrimSpace(provider), "unknown") {
			meta("processing_note", "Original transcription provider: "+provider+"; later edits or processing may be present.")
		}
	}
	return strings.Replace(document, "</head>", b.String()+"</head>", 1)
}

// AddClassificationProvenance projects the page's recorded processing data
// into the hOCR head using TPME element names.
func AddClassificationProvenance(document, recorded string) string {
	if strings.TrimSpace(recorded) == "" {
		return document
	}
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(recorded))
	metadata := "<meta name='tpme.application_parameters' content='" + escaped.String() + "' />\n"
	return strings.Replace(document, "</head>", metadata+"</head>", 1)
}
