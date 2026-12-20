package tests

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elsefind/dir2mcp/internal/config"
	"github.com/elsefind/dir2mcp/internal/ingest"
	"github.com/elsefind/dir2mcp/internal/model"
	"github.com/elsefind/dir2mcp/tests/testutil"
)

// SPEC §8.2.4 decoded_by (spec 0.115.0, dir2mcp #1165). Under a route,
// provider and model on a transcript keep naming the active (default) STT
// identity, so a reader that named the engine from them showed the default
// model for text a routed checkpoint decoded. Every machine STT transcript that
// one profile decoded now records decoded_by: "<profile>|<model>" of that
// profile. A sidecar, a translation and a window transcript whose ranges name
// different profiles record none. The field never joins the derivation
// identity, so an upgrade decodes nothing again.

// engineMeta is the wire shape of the engine fields on a transcript meta_json.
type engineMeta struct {
	Source          string  `json:"source"`
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	Route           string  `json:"route"`
	RouteFallbackBy string  `json:"route_fallback_by"`
	DecodedBy       *string `json:"decoded_by"`
}

func decodeEngineMeta(t *testing.T, metaJSON string) engineMeta {
	t.Helper()
	var m engineMeta
	if err := json.Unmarshal([]byte(metaJSON), &m); err != nil {
		t.Fatalf("decode meta_json %q: %v", metaJSON, err)
	}
	return m
}

func assertDecodedBy(t *testing.T, label string, m engineMeta, want string) {
	t.Helper()
	switch {
	case want == "" && m.DecodedBy != nil:
		t.Errorf("%s: decoded_by = %q, want absent", label, *m.DecodedBy)
	case want != "" && m.DecodedBy == nil:
		t.Errorf("%s: decoded_by absent, want %q", label, want)
	case want != "" && *m.DecodedBy != want:
		t.Errorf("%s: decoded_by = %q, want %q", label, *m.DecodedBy, want)
	}
}

// lastRepMeta decodes the meta_json of the last persisted representation.
func lastRepMeta(t *testing.T, reps []model.Representation) engineMeta {
	t.Helper()
	if len(reps) == 0 {
		t.Fatal("no representation persisted")
	}
	return decodeEngineMeta(t, reps[len(reps)-1].MetaJSON)
}

// TestDecodedBy_ItemRouteNamesTheCheckpoint is the #1165 case: the identifier
// hears Persian, the Persian checkpoint decodes, and decoded_by names it while
// provider/model keep naming the default profile (the §8.6.7 identity).
func TestDecodedBy_ItemRouteNamesTheCheckpoint(t *testing.T) {
	h := newItemRouteHarness(t, "fail", "")
	h.stt.setLID("fa", 0.93, false)
	h.run(t, "talks/fa.m4a", []byte(strings.Repeat("a", 4000)))

	m := lastRepMeta(t, h.store.reps)
	assertDecodedBy(t, "routed item", m, "ckpt-fa|"+modelFA)
	if m.Provider != "whisper" || m.Model != modelDefault || m.Route != "ckpt-fa" {
		t.Errorf("provider/model/route = %q/%q/%q, want whisper/%s/ckpt-fa: provider and model keep their meaning", m.Provider, m.Model, m.Route, modelDefault)
	}
}

// TestDecodedBy_ItemDefaultDecodes: a language with no route, and an
// identifier that gives no signal, both leave the default profile decoding,
// and decoded_by names it.
func TestDecodedBy_ItemDefaultDecodes(t *testing.T) {
	for name, lid := range map[string]struct {
		lang string
		fail bool
	}{
		"unrouted language": {lang: "ru"},
		"identifier failed": {fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newItemRouteHarness(t, "fail", "")
			h.stt.setLID(lid.lang, 0.9, lid.fail)
			h.run(t, "talks/default.m4a", []byte(strings.Repeat("b", 4000)))
			assertDecodedBy(t, name, lastRepMeta(t, h.store.reps), "whisper|"+modelDefault)
		})
	}
}

// TestDecodedBy_ItemPinNamesThePinnedProfile: an operator pin selects the
// route for every item (§8.2.1) and records no route; decoded_by still names
// the profile that decoded.
func TestDecodedBy_ItemPinNamesThePinnedProfile(t *testing.T) {
	h := newItemRouteHarness(t, "fail", "    stt_language: fa\n")
	h.run(t, "talks/pinned.m4a", []byte(strings.Repeat("c", 4000)))

	m := lastRepMeta(t, h.store.reps)
	if m.Route != "" {
		t.Errorf("route = %q under a pin, want none", m.Route)
	}
	assertDecodedBy(t, "pinned item", m, "ckpt-fa|"+modelFA)
}

// TestDecodedBy_ItemFallbackEqualsRouteFallbackBy: the route fails, the
// default profile decodes once, and decoded_by equals route_fallback_by.
func TestDecodedBy_ItemFallbackEqualsRouteFallbackBy(t *testing.T) {
	h := newItemRouteHarness(t, "default", "")
	h.stt.setLID("kk", 0.9, false)
	h.run(t, "talks/kk.m4a", []byte(strings.Repeat("d", 4000)))

	m := lastRepMeta(t, h.store.reps)
	if m.RouteFallbackBy == "" {
		t.Fatalf("no route_fallback_by on a fallback result: %+v", m)
	}
	assertDecodedBy(t, "fallback", m, m.RouteFallbackBy)
	assertDecodedBy(t, "fallback", m, "whisper|"+modelDefault)
}

// TestDecodedBy_CacheHitRestoresIt: a second run over the same bytes makes no
// STT request and records the same decoded_by.
func TestDecodedBy_CacheHitRestoresIt(t *testing.T) {
	h := newItemRouteHarness(t, "fail", "")
	h.stt.setLID("fa", 0.93, false)
	content := []byte(strings.Repeat("e", 4000))
	h.run(t, "talks/cached.m4a", content)
	before := len(h.stt.seen())

	h.store.reps, h.store.chunks = nil, nil
	h.run(t, "talks/cached.m4a", content)
	if len(h.stt.seen()) != before {
		t.Fatalf("the second run made STT requests, want a cache hit")
	}
	assertDecodedBy(t, "cache hit", lastRepMeta(t, h.store.reps), "ckpt-fa|"+modelFA)
}

// TestDecodedBy_FollowsARecoveredRetry: a fallback result names the default
// profile; once the due retry recovers on the route, decoded_by names the
// route (it follows each decode).
func TestDecodedBy_FollowsARecoveredRetry(t *testing.T) {
	h := newFallbackItemHarness(t, "default")
	content := []byte(strings.Repeat("f", 4000))
	h.seedFallback(t, content)
	assertDecodedBy(t, "fallback", lastRepMeta(t, h.store.reps), fbDefaultID)

	h.stt.set(false, false)
	h.now = h.now.Add(24 * time.Hour)
	h.mustRun(t, content)
	assertDecodedBy(t, "recovered retry", lastRepMeta(t, h.store.reps), "ckpt-kk|"+fbModelKK)
}

// TestDecodedBy_UnroutedSTTAndNotOnSidecarOrTranslation: with no route at all
// the default profile is recorded; a sidecar transcript and a translated
// transcript record none.
func TestDecodedBy_UnroutedSTTAndNotOnSidecarOrTranslation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := ingest.DiscoveredFile{RelPath: "talk.mp3", SizeBytes: 10, MTimeUnix: time.Now().Unix()}

	t.Run("stt and its translation", func(t *testing.T) {
		root := testutil.TempDir(t)
		writeFile(t, filepath.Join(root, "talk.mp3"), "fake-audio")
		st := newRealStore(t)
		svc := sttService(t, root, testutil.TempDir(t), st, "whisper", "whisper-large-v3", "fr", &fakeTranscriber{text: "[00:00] bonjour"})
		svc.SetTranslator(&recordingGenerator{out: "[00:00] hello"}, "mistral", "mistral-large", []string{"en"})
		if err := svc.ProcessDocument(ctx, f, nil, false); err != nil {
			t.Fatalf("ProcessDocument: %v", err)
		}
		assertDecodedBy(t, "stt", decodeEngineMeta(t, transcriptMetaFor(t, st, "talk.mp3")), "whisper|whisper-large-v3")
		en, err := st.RepresentationMetaByType(ctx, "talk.mp3", ingest.TranscriptRepType("en"))
		if err != nil || !strings.Contains(en, `"source":"translation"`) {
			t.Fatalf("translated transcript meta = %q, err %v", en, err)
		}
		assertDecodedBy(t, "translation", decodeEngineMeta(t, en), "")
	})

	t.Run("sidecar", func(t *testing.T) {
		root := testutil.TempDir(t)
		writeFile(t, filepath.Join(root, "talk.mp3"), "fake-audio")
		writeFile(t, filepath.Join(root, "talk.vtt"), "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nauthored caption\n")
		st := newRealStore(t)
		svc := mustNewIngestService(t, config.Config{RootDir: root, StateDir: testutil.TempDir(t), STTProvider: "off"}, st)
		svc.SetTranscriber(&explodingTranscriber{t: t})
		svc.SetSTTIdentity("whisper", "whisper-large-v3")
		if err := svc.ProcessDocument(ctx, f, nil, false); err != nil {
			t.Fatalf("ProcessDocument: %v", err)
		}
		m := decodeEngineMeta(t, transcriptMetaFor(t, st, "talk.mp3"))
		if m.Source != "sidecar" {
			t.Fatalf("source = %q, want sidecar", m.Source)
		}
		assertDecodedBy(t, "sidecar", m, "")
	})
}

// TestDecodedBy_UpgradeDecodesNothingAgain: a transcript stored before 0.115.0
// carries no decoded_by. It is not stale, so a scan with the same identity
// makes no STT request.
func TestDecodedBy_UpgradeDecodesNothingAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := testutil.TempDir(t)
	writeFile(t, filepath.Join(root, "talk.mp3"), "fake-audio")
	st := newRealStore(t)
	stateDir := testutil.TempDir(t)
	f := ingest.DiscoveredFile{RelPath: "talk.mp3", SizeBytes: 10, MTimeUnix: time.Now().Unix()}

	svc1 := sttService(t, root, stateDir, st, "whisper", "whisper-large-v3", "en", &fakeTranscriber{text: "[00:00] hello"})
	if err := svc1.ProcessDocument(ctx, f, nil, false); err != nil {
		t.Fatalf("scan1: %v", err)
	}
	// Rewrite the stored row as a pre-0.115.0 transcript: no decoded_by.
	var meta map[string]any
	if err := json.Unmarshal([]byte(transcriptMetaFor(t, st, "talk.mp3")), &meta); err != nil {
		t.Fatal(err)
	}
	if _, ok := meta["decoded_by"]; !ok {
		t.Fatalf("scan1 recorded no decoded_by: %v", meta)
	}
	delete(meta, "decoded_by")
	old, _ := json.Marshal(meta)
	doc, err := st.GetDocumentByPath(ctx, "talk.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRepresentation(ctx, model.Representation{DocID: doc.DocID, RepType: ingest.RepTypeTranscript, RepHash: "pre-0.115.0", MetaJSON: string(old)}); err != nil {
		t.Fatal(err)
	}

	tr2 := &fakeTranscriber{text: "[00:00] hello"}
	svc2 := sttService(t, root, stateDir, st, "whisper", "whisper-large-v3", "en", tr2)
	if err := svc2.ProcessDocument(ctx, f, nil, false); err != nil {
		t.Fatalf("scan2: %v", err)
	}
	if tr2.calls != 0 {
		t.Fatalf("scan2 STT calls = %d, want 0: a transcript without decoded_by is not stale", tr2.calls)
	}
}

// newDecodedByWindowHarness is the window-scope harness with a config that
// binds the Ukrainian route to a profile and model, so the route table names
// the model of the route. The route's transcriber is the fake uk.
func newDecodedByWindowHarness(t *testing.T, def, uk *langWindowTranscriber) (*windowSTTHarness, []byte) {
	t.Helper()
	yaml := "" +
		"providers:\n" +
		"  whisper-uk:\n" +
		"    kind: whisper\n" +
		"    base_url: http://127.0.0.1:1\n" +
		"    stt_model: large-v3-uk\n" +
		"    stt_languages: [uk]\n" +
		"media:\n" +
		"  stt:\n" +
		"    language_scope: window\n" +
		"    language_providers:\n" +
		"      uk: whisper-uk\n"
	path := filepath.Join(testutil.TempDir(t), ".dir2mcp.yaml")
	writeFile(t, path, yaml)
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	cfg.StateDir = testutil.TempDir(t)
	cfg.QualityGatesEnabled = false
	content := make([]byte, 300_000)
	h := &windowSTTHarness{store: &fakeIngestStore{}, logs: &syncBuffer{}, stateDir: cfg.StateDir}
	h.svc = mustNewIngestService(t, cfg, h.store)
	h.svc.SetLogger(log.New(h.logs, "", 0))
	h.svc.SetTranscriber(def)
	h.svc.SetSTTIdentity("whisper", "large-v3")
	h.svc.SetLanguageScope("window")
	h.svc.SetRouteTranscriber("uk", uk, "whisper-uk", []string{"uk"})
	h.svc.ProbeDurationFunc = func(context.Context, string) (time.Duration, error) {
		return scopeTotalMS * time.Millisecond, nil
	}
	h.svc.ExtractSegmentFunc = func(_ context.Context, _ string, startMS, endMS int) ([]byte, error) {
		return make([]byte, len(content)*(endMS-startMS)/scopeTotalMS), nil
	}
	return h, content
}

// TestDecodedBy_WindowScope: one profile for every range records decoded_by
// (the default profile, or a route with the model the route table binds); a
// refused range does not count; ranges on different profiles record none.
func TestDecodedBy_WindowScope(t *testing.T) {
	t.Parallel()
	t.Run("every range on the default profile", func(t *testing.T) {
		t.Parallel()
		def := &langWindowTranscriber{def: langReply{lang: "ru", conf: 0.9}}
		h, content := newDecodedByWindowHarness(t, def, &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.9}})
		runScoped(t, h, "talks/ru.m4a", content)
		assertDecodedBy(t, "default", lastRepMeta(t, h.store.reps), "whisper|large-v3")
	})
	t.Run("every range on the route", func(t *testing.T) {
		t.Parallel()
		def := &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.9}}
		h, content := newDecodedByWindowHarness(t, def, &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.95}})
		m := runScoped(t, h, "talks/uk.m4a", content)
		for _, e := range m.Coverage.Languages {
			if e.Route != "whisper-uk" {
				t.Fatalf("coverage.languages = %+v, want every range on whisper-uk", m.Coverage.Languages)
			}
		}
		assertDecodedBy(t, "route", lastRepMeta(t, h.store.reps), "whisper-uk|large-v3-uk")
	})
	t.Run("ranges on different profiles", func(t *testing.T) {
		t.Parallel()
		def := &langWindowTranscriber{script: map[int]langReply{1: {lang: "ru", conf: 0.9}, 2: {lang: "uk", conf: 0.9}}, def: langReply{lang: "ru", conf: 0.9}}
		h, content := newDecodedByWindowHarness(t, def, &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.95}})
		m := runScoped(t, h, "talks/mixed.m4a", content)
		routes := map[string]bool{}
		for _, e := range m.Coverage.Languages {
			routes[e.Route] = true
		}
		if len(routes) < 2 {
			t.Fatalf("coverage.languages = %+v, want ranges on two profiles", m.Coverage.Languages)
		}
		assertDecodedBy(t, "mixed", lastRepMeta(t, h.store.reps), "")
	})
	t.Run("a route that resolves to no profile: no guess", func(t *testing.T) {
		t.Parallel()
		def := &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.9}}
		h, content := newScopedHarness(t, def, scopeTotalMS)
		h.svc.SetRouteTranscriber("uk", &langWindowTranscriber{def: langReply{lang: "uk", conf: 0.95}}, "unconfigured-uk", []string{"uk"})
		m := runScoped(t, h, "talks/unknown.m4a", content)
		for _, e := range m.Coverage.Languages {
			if e.Route != "unconfigured-uk" {
				t.Fatalf("coverage.languages = %+v, want every range on unconfigured-uk", m.Coverage.Languages)
			}
		}
		assertDecodedBy(t, "unknown route", lastRepMeta(t, h.store.reps), "")
	})
	t.Run("a refused range does not count", func(t *testing.T) {
		t.Parallel()
		tr := &langWindowTranscriber{script: map[int]langReply{3: {lang: "uk", conf: 0.9}}, def: langReply{lang: "ru", conf: 0.9}}
		h, content := newScopedHarness(t, tr, scopeTotalMS)
		h.svc.SetSTTLanguages([]string{"ru"})
		h.svc.SetOnUncoveredLanguage("skip")
		m := runScoped(t, h, "talks/refused.m4a", content)
		if len(m.Coverage.Refused) != 1 {
			t.Fatalf("refused = %+v, want one refused range", m.Coverage.Refused)
		}
		assertDecodedBy(t, "refused", lastRepMeta(t, h.store.reps), "whisper|large-v3")
	})
}

// TestDecodedBy_IsNotPartOfTheIdentity pins §8.2.4/§8.6.7: decoded_by never
// joins the derivation identity, so a routed transcript recorded before
// 0.115.0 (without it), or with another value, is not stale.
func TestDecodedBy_IsNotPartOfTheIdentity(t *testing.T) {
	t.Parallel()
	base := `{"source":"stt","provider":"whisper","model":"large-v3","language":"ru","language_source":"detected",` +
		`"language_scope":"item","language_routes":"@identifier=lid|lid-model|probe=30s,ru=gigaam|gigaam-v3","route":"gigaam"`
	without, ok := ingest.TranscriptIdentityFromMetaForTest(base + `}`)
	if !ok {
		t.Fatal("no identity recorded for a machine transcript")
	}
	for _, by := range []string{"gigaam|gigaam-v3", "whisper|large-v3", "other|model"} {
		with, ok := ingest.TranscriptIdentityFromMetaForTest(base + `,"decoded_by":"` + by + `"}`)
		if !ok || with != without {
			t.Errorf("decoded_by %q changed the identity: %q, want %q", by, with, without)
		}
	}
}

// newYAMLRouteHarness is newItemRouteHarness over a config the test writes.
// "{URL}" in yaml is replaced by the fake STT server's address.
func newYAMLRouteHarness(t *testing.T, yaml string) *itemRouteHarness {
	t.Helper()
	stt := newRouteSTTServer(t)
	path := filepath.Join(t.TempDir(), ".dir2mcp.yaml")
	writeFile(t, path, strings.ReplaceAll(yaml, "{URL}", stt.srv.URL))
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.StateDir = t.TempDir()
	cfg.QualityGatesEnabled = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate config: %v", err)
	}
	h := &itemRouteHarness{store: &fakeIngestStore{}, logs: &syncBuffer{}, stt: stt}
	h.svc = mustNewIngestService(t, cfg, h.store)
	h.svc.SetLogger(log.New(h.logs, "", 0))
	h.svc.ProbeDurationFunc = func(context.Context, string) (time.Duration, error) { return 10 * time.Second, nil }
	h.svc.ExtractSegmentFunc = func(context.Context, string, int, int) ([]byte, error) { return []byte("slice"), nil }
	return h
}

// routeYAML is a default profile (with defaultExtra appended), a Persian
// route whose model is faModel, a broken Kazakh route, and the identifier.
func routeYAML(defaultExtra, faModel string) string {
	return "" +
		"stt_provider: whisper\n" +
		"providers:\n" +
		"  whisper:\n" +
		"    kind: whisper\n" +
		"    base_url: {URL}\n" +
		defaultExtra +
		"  ckpt-fa:\n" +
		"    kind: whisper\n" +
		"    base_url: {URL}\n" +
		"    stt_model: " + faModel + "\n" +
		"  ckpt-broken:\n" +
		"    kind: whisper\n" +
		"    base_url: {URL}\n" +
		"    stt_model: " + modelBroken + "\n" +
		"  lid:\n" +
		"    kind: whisper\n" +
		"    base_url: {URL}\n" +
		"    stt_model: " + modelLID + "\n" +
		"media:\n" +
		"  stt:\n" +
		"    language_identifier: lid\n" +
		"    on_route_error: default\n" +
		"    language_providers:\n" +
		"      fa: ckpt-fa\n" +
		"      kk: ckpt-broken\n"
}

// TestDecodedBy_RouteModelIsRecordedWhole: the model comes from the resolved
// profile, so a model name with a "+" is not cut at it.
func TestDecodedBy_RouteModelIsRecordedWhole(t *testing.T) {
	h := newYAMLRouteHarness(t, routeYAML("    stt_model: "+modelDefault+"\n", "ckpt-fa+punct"))
	h.stt.setLID("fa", 0.93, false)
	h.run(t, "talks/plus.m4a", []byte(strings.Repeat("p", 4000)))
	assertDecodedBy(t, "plus model", lastRepMeta(t, h.store.reps), "ckpt-fa|ckpt-fa+punct")
}

// TestDecodedBy_NoModelNoGuess: a default profile with no stt_model leaves
// the model to the adapter, so decoded_by is not recorded: not on a plain
// decode, and not from the model-less route_fallback_by of a fallback.
func TestDecodedBy_NoModelNoGuess(t *testing.T) {
	for name, lang := range map[string]string{"default decode": "ru", "fallback": "kk"} {
		t.Run(name, func(t *testing.T) {
			h := newYAMLRouteHarness(t, routeYAML("", modelFA))
			h.stt.setLID(lang, 0.9, false)
			h.run(t, "talks/nomodel.m4a", []byte(strings.Repeat("n", 4000)))
			m := lastRepMeta(t, h.store.reps)
			if lang == "kk" && m.RouteFallbackBy != "whisper|" {
				t.Fatalf("route_fallback_by = %q, want the model-less stamp whisper|", m.RouteFallbackBy)
			}
			assertDecodedBy(t, name, m, "")
		})
	}
}
