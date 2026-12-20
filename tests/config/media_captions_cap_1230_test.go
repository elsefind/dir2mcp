package tests

import (
	"strings"
	"testing"

	"github.com/elsefind/dir2mcp/internal/config"
)

// SPEC §8.11.1 (spec 0.114.0, #1230): media.captions.max_output_tokens. Unset
// by default, so each caption request is the request of earlier versions. A
// set value is at least 64 and an integer.

func TestMediaCaptionsCap1230_UnsetByDefault(t *testing.T) {
	cfg := config.Default()
	if cfg.CaptionsMaxOutputTokens != nil {
		t.Fatalf("default cap = %d, want unset", *cfg.CaptionsMaxOutputTokens)
	}
	if config.MinCaptionsMaxOutputTokens != 64 {
		t.Fatalf("MinCaptionsMaxOutputTokens = %d, want 64", config.MinCaptionsMaxOutputTokens)
	}
}

func TestMediaCaptionsCap1230_KeyLoads(t *testing.T) {
	clearVisionKeys(t)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"nested", "media:\n  captions:\n    max_output_tokens: 512\n", 512},
		{"dotted", "media.captions.max_output_tokens: 512\n", 512},
		{"underscore", "media_captions_max_output_tokens: 512\n", 512},
		{"minimum", "media:\n  captions:\n    max_output_tokens: 64\n", 64},
		{"set to 4096", "media:\n  captions:\n    max_output_tokens: 4096\n", 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := captionsLoad(t, "version: 1\n"+tc.body)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.CaptionsMaxOutputTokens == nil || *cfg.CaptionsMaxOutputTokens != tc.want {
				t.Fatalf("cap = %v, want %d", cfg.CaptionsMaxOutputTokens, tc.want)
			}
		})
	}
	cfg, err := captionsLoad(t, "version: 1\nmedia:\n  captions:\n    enabled: false\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.CaptionsMaxOutputTokens != nil {
		t.Fatalf("cap = %d, want unset when the key is absent", *cfg.CaptionsMaxOutputTokens)
	}
}

func TestMediaCaptionsCap1230_ConfigInvalid(t *testing.T) {
	clearVisionKeys(t)
	for _, tc := range []struct {
		name string
		body string
	}{
		{"below 64", "media:\n  captions:\n    max_output_tokens: 63\n"},
		{"zero", "media:\n  captions:\n    max_output_tokens: 0\n"},
		{"negative", "media.captions.max_output_tokens: -1\n"},
		{"not an integer", "media:\n  captions:\n    max_output_tokens: many\n"},
		{"a float", "media:\n  captions:\n    max_output_tokens: 512.5\n"},
		{"null", "media:\n  captions:\n    max_output_tokens: null\n"},
		{"nested inline sequence", "media:\n  captions:\n    max_output_tokens: [512]\n"},
		{"nested empty sequence", "media:\n  captions:\n    max_output_tokens: []\n"},
		{"dotted inline sequence", "media.captions.max_output_tokens: [512]\n"},
		{"flat empty sequence", "media_captions_max_output_tokens: []\n"},
		{"block sequence", "media:\n  captions:\n    max_output_tokens:\n      - 512\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := captionsLoad(t, "version: 1\n"+tc.body)
			if err == nil {
				t.Fatal("expected CONFIG_INVALID naming media.captions.max_output_tokens")
			}
			if !strings.Contains(err.Error(), "CONFIG_INVALID") || !strings.Contains(err.Error(), "media.captions.max_output_tokens") {
				t.Fatalf("err = %v, want a CONFIG_INVALID naming media.captions.max_output_tokens", err)
			}
		})
	}
}

// An unset cap is written as no key, so it reads back unset; a set cap
// round-trips.
func TestMediaCaptionsCap1230_SnapshotRoundTrips(t *testing.T) {
	clearVisionKeys(t)
	cfg, err := captionsLoad(t, "version: 1\n"+captionsVisionYAML+"media.shots.detector: ffmpeg\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got, raw := captionsSaveAndLoad(t, cfg)
	if strings.Contains(raw, "media_captions_max_output_tokens") {
		t.Fatalf("an unset cap was written:\n%s", raw)
	}
	if got.CaptionsMaxOutputTokens != nil {
		t.Fatalf("an unset cap read back as %d", *got.CaptionsMaxOutputTokens)
	}
	cap512 := 512
	cfg.CaptionsMaxOutputTokens = &cap512
	got, _ = captionsSaveAndLoad(t, cfg)
	if got.CaptionsMaxOutputTokens == nil || *got.CaptionsMaxOutputTokens != 512 {
		t.Fatalf("the cap did not round-trip: %v", got.CaptionsMaxOutputTokens)
	}
}
