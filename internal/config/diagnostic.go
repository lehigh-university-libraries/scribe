package config

import "strings"

// Diagnostic identifies a failed configuration check without logging values
// from configuration files, environment variables, or parser error messages.
func Diagnostic(err error) string {
	if err == nil {
		return "none"
	}
	message := err.Error()
	for _, endpoint := range []string{"llm.ollama", "llm.chandra", "llm.lighton", "llm.mistral_ocr", "llm.openai_compatible", "segmentation_service", "pdf_export_url"} {
		for _, suffix := range []string{
			".audience requires " + endpoint + ".url",
			".audience must be a canonical HTTPS origin without a trailing slash or path",
			".url must use HTTPS when an audience is configured",
			".url and " + endpoint + ".audience must use the same exact origin",
			".url must be an absolute HTTP(S) URL without credentials, query, or fragment",
		} {
			if message == endpoint+suffix {
				return endpoint + suffix
			}
		}
	}
	// These are fixed validation messages, not interpolated configuration.
	for _, known := range []string{
		"secret Manager requires a prod, dev, or pr-N deployment workspace",
		"pagination.signing_key must contain between 32 and 1024 non-whitespace bytes",
		"public_base_url must be an absolute HTTP(S) URL without credentials, query, or fragment",
		"cors.allowed_origins must not contain wildcard '*' when credentials are enabled",
		"auth.preview_anonymous is allowed only for the matching HTTPS pr-N run.app deployment",
		"annotation.triplet_presentation_base, annotation.triplet_presentation_internal_base, and annotation.triplet_presentation_write_token must be configured together",
		"annotation.triplet_presentation_base must use HTTPS except on loopback",
		"iiif.internal_base, iiif.source_base, and iiif.source_read_token must be configured together",
		"iiif.source_read_token must contain between 32 and 1024 non-whitespace bytes",
		"iiif.source_base path must be exactly /static/uploads",
	} {
		if message == known {
			return known
		}
	}
	// Prefixes are fixed names; never return the remainder of the error.
	for _, prefix := range []string{
		"parse SCRIBE_HOSTED_REPLICAS_JSON", "invalid SCRIBE_HOSTED_REPLICAS_JSON", "parse config", "read /etc/scribe/config.yaml", "parse OLLAMA_MODEL_ENDPOINTS_JSON", "parse OLLAMA_MODELS_JSON",
		"parse SEGMENTATION_MODEL_ENDPOINTS_JSON", "parse SEGMENTATION_MODELS_JSON",
		"trusted proxy CIDRs", "trusted proxy hosts", "server.trusted_proxy_cidrs", "server.trusted_proxy_hosts",
		"public_base_url", "pagination.signing_key", "cors.allowed_origins", "auth.preview_anonymous", "auth.external_jwt_issuers",
		"observability.", "transcription.", "processing.", "storage.", "iiif.", "annotation.",
		"llm.ollama", "llm.chandra", "llm.lighton", "llm.mistral_ocr", "llm.openai_compatible", "llm.line_transcribe_concurrency",
		"segmentation_service", "pdf_export_url", "gemini output token", "gemini thinking level", "invalid gemini thinking level",
		"vault path", "vault database path",
	} {
		if strings.HasPrefix(message, prefix) {
			return prefix
		}
	}
	return "unclassified configuration error"
}
