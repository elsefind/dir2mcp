package tests

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/elsefind/dir2mcp/internal/model"
)

// SPEC §8.2.4 reader rule (spec 0.115.0, dir2mcp #1165): a reader that names
// the engine of a transcript uses decoded_by when it is present. Absent, it
// names no engine for a sidecar, the translate pair for a translation, the
// route of each range under window scope, the route with the model
// language_routes binds to it, and else provider and model.

const routesWithIdentifier = "@identifier=lid|large-v3|probe=30s,ru=gigaam|gigaam-v3,uk=whisper-uk|large-v3-uk"

func enginesOf(t *testing.T, metaJSON string) []string {
	t.Helper()
	var m model.TranscriptEngineMeta
	if err := json.Unmarshal([]byte(metaJSON), &m); err != nil {
		t.Fatalf("decode %q: %v", metaJSON, err)
	}
	return m.Engines()
}

func TestTranscriptEngines_ReaderOrder(t *testing.T) {
	cases := []struct {
		name string
		meta string
		want string
	}{
		{"decoded_by wins over provider and model (the #1165 case)",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"gigaam","language_routes":"` + routesWithIdentifier + `","decoded_by":"gigaam|gigaam-v3"}`,
			"gigaam/gigaam-v3"},
		{"decoded_by on an unrouted transcript",
			`{"source":"stt","provider":"whisper","model":"large-v3","decoded_by":"whisper|large-v3"}`,
			"whisper/large-v3"},
		{"a sidecar names no engine",
			`{"source":"sidecar","language":"en"}`,
			""},
		{"a translation names the translate pair",
			`{"source":"translation","provider":"whisper","model":"large-v3","translate_provider":"openai","translate_model":"gpt-4o"}`,
			"openai/gpt-4o"},
		{"an older routed transcript: route and the model language_routes binds",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"gigaam","language_routes":"` + routesWithIdentifier + `"}`,
			"gigaam/gigaam-v3"},
		{"an older transcript on the default route",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"whisper","language_routes":"` + routesWithIdentifier + `"}`,
			"whisper/large-v3"},
		{"a route with no bound model is not named as the default model",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"other","language_routes":"` + routesWithIdentifier + `"}`,
			"other"},
		{"the identifier is not a decoder",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"lid","language_routes":"` + routesWithIdentifier + `"}`,
			"lid"},
		{"an older item fallback transcript: route is the default profile, not the failed candidate",
			`{"source":"stt","provider":"whisper","model":"large-v3","route":"whisper","route_fallback_from":"gigaam","route_fallback_by":"whisper|large-v3","language_routes":"` + routesWithIdentifier + `"}`,
			"whisper/large-v3"},
		{"an older unrouted transcript: provider and model",
			`{"source":"stt","provider":"whisper","model":"large-v3"}`,
			"whisper/large-v3"},
		{"an older transcript from before the identity was recorded",
			`{"timestamps":true}`,
			""},
		{"a window transcript on two profiles: each range's engine",
			`{"source":"stt","provider":"whisper","model":"large-v3","language_scope":"window","language_routes":"uk=whisper-uk|large-v3-uk",` +
				`"coverage":{"windows_attempted":3,"languages":[{"start_ms":0,"end_ms":1,"route":"whisper"},{"start_ms":1,"end_ms":2,"route":"whisper-uk"},{"start_ms":2,"end_ms":3,"route":"whisper"}]}}`,
			"whisper/large-v3,whisper-uk/large-v3-uk"},
	}
	for _, tc := range cases {
		if got := strings.Join(enginesOf(t, tc.meta), ","); got != tc.want {
			t.Errorf("%s: engines = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLanguageRoutesModel(t *testing.T) {
	cases := []struct {
		routes, profile, want string
		ok                    bool
	}{
		{routesWithIdentifier, "gigaam", "gigaam-v3", true},
		{routesWithIdentifier, "whisper-uk", "large-v3-uk", true},
		{routesWithIdentifier, "lid", "", false},
		{"fa=first|m1+second|m2", "second", "", false},
		{"fa=unresolved+second|m2", "unresolved", "", false},
		{"fa=first|m1+second|m2", "first", "", false},
		{"fa=a|ckpt+punct|v2", "a", "", false},
		{"fa=a|ckpt,punct,uk=b|m", "a", "", false},
		{"fa=a|ckpt,punct,uk=b|m", "b", "m", true},
		{"fa=a|m=1,uk=b|m", "a", "m=1", true},
		{"fa=nomodel|", "nomodel", "", false},
		{"", "gigaam", "", false},
	}
	for _, tc := range cases {
		got, ok := model.LanguageRoutesModel(tc.routes, tc.profile)
		if got != tc.want || ok != tc.ok {
			t.Errorf("LanguageRoutesModel(%q, %q) = %q, %v; want %q, %v", tc.routes, tc.profile, got, ok, tc.want, tc.ok)
		}
	}
}

// TestLanguageRoutesModel_AModelWithAPlusIsNotCutShort: the rendering does not
// escape a model name, so "ckpt+punct" renders as two items. The reader then
// binds no model, and names the route alone instead of a cut model.
func TestLanguageRoutesModel_AModelWithAPlusIsNotCutShort(t *testing.T) {
	if got, ok := model.LanguageRoutesModel("fa=ckpt-fa|ckpt+punct", "ckpt-fa"); ok {
		t.Errorf("bound %q from an ambiguous value, want no model", got)
	}
	meta := `{"source":"stt","provider":"whisper","model":"large-v3","route":"ckpt-fa","language_routes":"fa=ckpt-fa|ckpt+punct"}`
	if got := strings.Join(enginesOf(t, meta), ","); got != "ckpt-fa" {
		t.Errorf("engines = %q, want the route alone", got)
	}
	meta = `{"source":"stt","provider":"whisper","model":"large-v3","route":"ckpt-fa","decoded_by":"ckpt-fa|ckpt+punct"}`
	if got := strings.Join(enginesOf(t, meta), ","); got != "ckpt-fa/ckpt+punct" {
		t.Errorf("engines = %q, want decoded_by whole", got)
	}
}
