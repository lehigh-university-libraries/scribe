package server

import "testing"

func TestTesseractLanguageUsesInstalledPacks(t *testing.T) {
	installed := map[string]bool{
		"eng": true, "fra": true, "deu": true, "nor": true,
		"chi_sim": true, "chi_tra": true, "osd": true, "equ": true,
	}
	for code, want := range map[string]string{
		"eng": "eng", "fra": "fra", "DEU": "deu", "nob": "nor",
		"zho": "chi_sim+chi_tra", "cmn": "chi_sim+chi_tra",
		"unknown": "eng", "mixed": "eng", "amh": "eng",
		"osd": "eng", "equ": "eng", "eng+fra": "eng", "../../eng": "eng",
	} {
		if got := tesseractLanguage(code, func(pack string) bool { return installed[pack] }); got != want {
			t.Errorf("language %q = %q, want %q", code, got, want)
		}
	}
}
