package ocrimages

import (
	"strings"
	"testing"
)

const testRepo = "us-docker.pkg.dev/scribe-test/internal"

func TestMatrixBuildsSegmentationGLMOCRAndChandra(t *testing.T) {
	cfg, err := Load("../../config/ocr.yaml")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := Matrix(cfg, testRepo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[0].Key != "segmentor" || entries[1].Key != "ollama/glm-ocr:bf16" {
		t.Fatalf("image matrix = %+v", entries)
	}
	if entries[0].ServiceName != "scribe-segmentor" || entries[1].ServiceName != "ollama-glm-ocr-bf16" {
		t.Fatalf("service names = %+v", entries)
	}
	if strings.Contains(entries[0].BuildArgs, "TRANSCRIPTION") {
		t.Fatal("segmentation image includes recognition model")
	}
	for name, mutate := range map[string]func(*Config){
		"mutable base":    func(c *Config) { c.Ollama.BaseImage = "ollama:latest" },
		"unknown default": func(c *Config) { c.Kraken.DefaultSegmentationModel = "absent" },
		"unsafe file": func(c *Config) {
			m := c.Kraken.SegmentationModels["kraken"]
			m.File = "../untrusted.mlmodel"
			c.Kraken.SegmentationModels["kraken"] = m
		},
		"missing hash": func(c *Config) {
			m := c.Kraken.SegmentationModels["kraken"]
			m.SHA256 = ""
			c.Kraken.SegmentationModels["kraken"] = m
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := Load("../../config/ocr.yaml")
			if err != nil {
				t.Fatal(err)
			}
			mutate(&c)
			if _, err := Matrix(c, testRepo, "main"); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}

func TestRecognitionModelsArePinnedAndValidated(t *testing.T) {
	cfg, err := Load("../../config/ocr.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Kraken.RecognitionModels) != 2 || cfg.Kraken.RecognitionModels["catmus-medieval"].File != "catmus-medieval-1.6.0.mlmodel" || cfg.Kraken.RecognitionModels["mccatmus"].File != "McCATMuS_nfd_nofix_V1.mlmodel" {
		t.Fatalf("recognition catalog=%+v", cfg.Kraken.RecognitionModels)
	}
	model := cfg.Kraken.RecognitionModels["mccatmus"]
	model.SHA256 = ""
	cfg.Kraken.RecognitionModels["mccatmus"] = model
	if _, err := Matrix(cfg, testRepo, "main"); err == nil {
		t.Fatal("recognition checksum is required")
	}
}

func TestChandraBuildMatrixPinsArtifacts(t *testing.T) {
	cfg, err := Load("../../config/ocr.yaml")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := Matrix(cfg, testRepo, "main")
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, entry := range entries {
		if entry.Key == "chandra" {
			found = true
			if entry.File != "Dockerfile.chandra" || entry.Image != testRepo+"/scribe-chandra2-q4:main" || !strings.Contains(entry.BuildArgs, "CHANDRA_WEIGHTS_SHA256=") || !strings.Contains(entry.BuildArgs, "CHANDRA_REVISION=") {
				t.Fatalf("incomplete image: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatal("Chandra is not published")
	}
	cfg.Chandra.WeightsSHA256 = ""
	if _, err = Matrix(cfg, testRepo, "main"); err == nil {
		t.Fatal("unverified weights accepted")
	}
	cfg, _ = Load("../../config/ocr.yaml")
	cfg.Chandra.Repository = "another/chandra"
	if _, err = Matrix(cfg, testRepo, "main"); err == nil {
		t.Fatal("unofficial checkpoint accepted")
	}
}

func TestLightonBuildMatrixPinsArtifacts(t *testing.T) {
	cfg, err := Load("../../config/ocr.yaml")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := Matrix(cfg, testRepo, "main")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.Key == "lighton" {
			found = true
			if entry.File != "Dockerfile.lighton" || !strings.Contains(entry.BuildArgs, "LIGHTON_REVISION=") || !strings.Contains(entry.BuildArgs, "LIGHTON_WEIGHTS_SHA256=") {
				t.Fatalf("entry=%+v", entry)
			}
		}
	}
	if !found {
		t.Fatal("LightOn image missing")
	}
	cfg.Lighton.WeightsSHA256 = ""
	if _, err = Matrix(cfg, testRepo, "main"); err == nil {
		t.Fatal("unchecked weights accepted")
	}
	cfg, _ = Load("../../config/ocr.yaml")
	cfg.Lighton.Revision = "main"
	if _, err = Matrix(cfg, testRepo, "main"); err == nil {
		t.Fatal("unpinned revision accepted")
	}
}
