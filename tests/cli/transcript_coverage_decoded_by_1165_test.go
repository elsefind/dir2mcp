package tests

import (
	"context"
	"strings"
	"testing"

	"github.com/elsefind/dir2mcp/tests/testutil"
)

// SPEC §8.2.4 (spec 0.115.0, dir2mcp #1165): the §7.7 speech-coverage report
// names the engine that decoded a partial transcript. Under a route, provider
// and model name the active (default) STT identity, so the report named the
// default model for text a routed checkpoint decoded. It now reads decoded_by,
// and the §8.2.4 fallback order for a transcript recorded before 0.115.0.

// partialCoverage is a 1-of-8-window coverage record for the meta below.
const partialCoverage = `"coverage":{"windows_attempted":8,"windows_decoded":1,"decoded_ms":600000,"duration_ms":4380000,"ranges":[{"start_ms":0,"end_ms":600000}]`

func TestPartialTranscriptCoverage_NamesTheDecodingEngine(t *testing.T) {
	const routes = `"language_scope":"item","language_routes":"@identifier=lid|large-v3|probe=30s,ru=gigaam|gigaam-v3"`
	dir := testutil.TempDir(t)
	st := seedTranscripts(t, dir,
		// A routed item transcript from 0.115.0 on: decoded_by names the route.
		seedRep{relPath: "archive/routed.mp4", metaJSON: `{"source":"stt","provider":"whisper","model":"large-v3",` + routes +
			`,"route":"gigaam","decoded_by":"gigaam|gigaam-v3",` + partialCoverage + `}}`},
		// The same transcript recorded before 0.115.0: route plus language_routes.
		seedRep{relPath: "archive/older.mp4", metaJSON: `{"source":"stt","provider":"whisper","model":"large-v3",` + routes +
			`,"route":"gigaam",` + partialCoverage + `}}`},
		// A window transcript whose ranges name two profiles.
		seedRep{relPath: "archive/mixed.mp4", metaJSON: `{"source":"stt","provider":"whisper","model":"large-v3",` +
			`"language_scope":"window","language_routes":"uk=whisper-uk|large-v3-uk",` + partialCoverage +
			`,"languages":[{"start_ms":0,"end_ms":300000,"route":"whisper","covered":true},{"start_ms":300000,"end_ms":600000,"route":"whisper-uk","covered":true}]}}`},
	)
	defer func() { _ = st.Close() }()

	got, err := st.PartialTranscriptCoverage(context.Background())
	if err != nil {
		t.Fatalf("aggregate: %v", err)
	}
	if got.Transcripts != 3 {
		t.Fatalf("transcripts = %d, want 3", got.Transcripts)
	}
	want := "gigaam/gigaam-v3,whisper-uk/large-v3-uk,whisper/large-v3"
	if strings.Join(got.Providers, ",") != want {
		t.Errorf("providers = %v, want %s", got.Providers, want)
	}
}

func TestDoctorTranscriptCoverage_NamesTheRoutedEngineNotTheDefault(t *testing.T) {
	dir := testutil.TempDir(t)
	st := seedTranscripts(t, dir, seedRep{relPath: "archive/routed.mp4",
		metaJSON: `{"source":"stt","provider":"whisper","model":"large-v3","route":"gigaam","decoded_by":"gigaam|gigaam-v3",` + partialCoverage + `}}`})
	_ = st.Close()

	check, ok := doctorCheckNamed(t, dir, "transcript_coverage")
	if !ok {
		t.Fatalf("doctor has no transcript_coverage check")
	}
	if !strings.Contains(check.Detail, "Decoded by gigaam/gigaam-v3.") {
		t.Errorf("detail does not name the decoding engine: %q", check.Detail)
	}
	if strings.Contains(check.Detail, "whisper/large-v3") {
		t.Errorf("detail names the default profile, which did not decode the text: %q", check.Detail)
	}
}
