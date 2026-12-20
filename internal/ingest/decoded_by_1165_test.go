package ingest

import (
	"testing"

	"github.com/elsefind/dir2mcp/internal/model"
)

// SPEC §8.2.4 decoded_by (spec 0.115.0, dir2mcp #1165): the rule that picks the
// profile and model that decoded a transcript, over the record a decode leaves.

func decodedByService(scope string) *Service {
	return &Service{
		languageScope: scope,
		sttProvider:   "whisper",
		sttModel:      "large-v3",
		languageRouteIDs: map[string]string{
			"ru":               "gigaam|gigaam-v3",
			"uk":               "nomodel+whisper-uk|large-v3-uk",
			identifierRouteKey: "lid|lid-model|probe=30s",
		},
	}
}

func coverageWith(routes ...string) *TranscriptCoverage {
	cov := &TranscriptCoverage{}
	for i, r := range routes {
		cov.Languages = append(cov.Languages, model.CoverageLanguage{StartMS: i * 1000, EndMS: (i + 1) * 1000, Route: r, Covered: true})
	}
	return cov
}

func TestDecodedBy_ItemScope(t *testing.T) {
	s := decodedByService(languageScopeItem)
	cases := []struct {
		name string
		cov  *TranscriptCoverage
		rec  *itemRoute
		want string
	}{
		{"no route record: the default profile", nil, nil, "whisper|large-v3"},
		{"item windowed decode: the default profile", &TranscriptCoverage{WindowsAttempted: 3}, nil, "whisper|large-v3"},
		{"routed candidate", nil, &itemRoute{Language: "ru", Route: "gigaam"}, "gigaam|gigaam-v3"},
		{"second candidate of a list", nil, &itemRoute{Language: "uk", Route: "whisper-uk"}, "whisper-uk|large-v3-uk"},
		{"no route matched: the default", nil, &itemRoute{Language: "fr", Route: "whisper"}, "whisper|large-v3"},
		{"fallback: route_fallback_by", nil, &itemRoute{Language: "ru", Route: "whisper", FallbackFrom: "gigaam", FallbackBy: "whisper|large-v2"}, "whisper|large-v2"},
		{"fallback with no stamp: the default", nil, &itemRoute{Language: "ru", Route: "whisper", FallbackFrom: "gigaam"}, "whisper|large-v3"},
		{"fallback stamp with no model: not copied", nil, &itemRoute{Language: "ru", Route: "whisper", FallbackFrom: "gigaam", FallbackBy: "whisper|"}, "whisper|large-v3"},
		{"route outside the table: no guess", nil, &itemRoute{Language: "kk", Route: "unknown"}, ""},
		{"candidate with no model: no guess", nil, &itemRoute{Language: "uk", Route: "nomodel"}, ""},
		{"identifier profile is not a decoder", nil, &itemRoute{Language: "ru", Route: "lid"}, ""},
	}
	for _, tc := range cases {
		if got := s.decodedBy(tc.cov, tc.rec); got != tc.want {
			t.Errorf("%s: decoded_by = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDecodedBy_WindowScope(t *testing.T) {
	s := decodedByService(languageScopeWindow)
	cases := []struct {
		name string
		cov  *TranscriptCoverage
		want string
	}{
		{"every range on the default profile", coverageWith("whisper", "whisper", "whisper"), "whisper|large-v3"},
		{"every range on one route", coverageWith("gigaam", "gigaam"), "gigaam|gigaam-v3"},
		{"ranges on different profiles", coverageWith("whisper", "gigaam"), ""},
		{"a range with no route", coverageWith("whisper", ""), ""},
		{"no coverage.languages entry", &TranscriptCoverage{WindowsAttempted: 2}, ""},
		{"no coverage record (one unscoped request): the default", nil, "whisper|large-v3"},
	}
	for _, tc := range cases {
		if got := s.decodedBy(tc.cov, nil); got != tc.want {
			t.Errorf("%s: decoded_by = %q, want %q", tc.name, got, tc.want)
		}
	}

	// A refused range has no coverage.languages entry, so it does not count.
	refused := coverageWith("gigaam", "gigaam")
	refused.Refused = []model.RefusedRange{{StartMS: 2000, EndMS: 3000, Reason: model.RefusedLanguageUncovered}}
	if got := s.decodedBy(refused, nil); got != "gigaam|gigaam-v3" {
		t.Errorf("a refused range changed decoded_by: %q", got)
	}
}

func TestDecodedBy_DefaultProfileWithoutModelIsNotGuessed(t *testing.T) {
	s := &Service{languageScope: languageScopeItem, sttProvider: "whisper"}
	if got := s.decodedBy(nil, nil); got != "" {
		t.Errorf("decoded_by = %q for a profile with no stt_model, want none", got)
	}
	// route_fallback_by is stamped "whisper|" for such a profile; it is not
	// copied into decoded_by.
	rec := &itemRoute{Language: "ru", Route: "whisper", FallbackFrom: "gigaam", FallbackBy: "whisper|"}
	if got := s.decodedBy(nil, rec); got != "" {
		t.Errorf("decoded_by = %q from a model-less route_fallback_by, want none", got)
	}
}

// TestDecodedBy_IsNotPartOfTheIdentity pins §8.2.4/§8.6.7: decoded_by never
// joins the derivation identity, so a transcript recorded before 0.115.0
// (without it), or with another value, is not stale and is not decoded again.
func TestDecodedBy_IsNotPartOfTheIdentity(t *testing.T) {
	base := `{"source":"stt","provider":"whisper","model":"large-v3","language":"ru","language_source":"detected",` +
		`"language_scope":"item","language_routes":"@identifier=lid|lid-model|probe=30s,ru=gigaam|gigaam-v3","route":"gigaam"`
	without, ok := transcriptIdentityFromMeta(base + `}`)
	if !ok {
		t.Fatal("no identity recorded for a machine transcript")
	}
	for _, by := range []string{"gigaam|gigaam-v3", "whisper|large-v3", "other|model"} {
		with, ok := transcriptIdentityFromMeta(base + `,"decoded_by":"` + by + `"}`)
		if !ok || with != without {
			t.Errorf("decoded_by %q changed the identity: %q, want %q", by, with, without)
		}
	}
}
