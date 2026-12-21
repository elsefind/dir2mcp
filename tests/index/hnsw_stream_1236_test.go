package tests

import (
	"bytes"
	"context"
	"encoding/gob"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/elsefind/dir2mcp/internal/index"
	"github.com/elsefind/dir2mcp/internal/model"
)

// Issue #1236: a memory-backend save held a full copy of the vectors and a gob
// buffer the size of the file, and a load held a buffer the size of the file.
// The index now saves a stream of small gob values. These tests check the
// round trip, the upgrade from a single-value v2 file, damaged files, and the
// memory that a save and a load allocate.

const streamMagic = "D2MHNS1\n"

// streamPayload gives each chunk a payload with distinct values in every field
// kind, so a field that the stream drops or moves shows in the comparison.
func streamPayload(id uint64) model.IndexPayload {
	return model.IndexPayload{
		ChunkID:  id,
		RelPath:  "dir/doc-" + string(rune('a'+id%26)) + ".mp4",
		DocType:  "video",
		RepType:  "caption",
		Modality: "text",
		Title:    "title",
		StartMS:  int(id) * 1000,
		EndMS:    int(id)*1000 + 500,
		Language: "ru",
		Snippet:  "snippet",
		// Several attribute keys: gob writes a map in no fixed order, so the
		// comparison is of the decoded state, not of the bytes.
		Span: model.Span{Kind: "time", StartMS: int(id) * 1000, EndMS: int(id)*1000 + 500,
			Attributes: map[string]string{"speaker": "S1", "lang": "ru", "part": string(rune('a' + id%5))}},
		MediaRef: "media",
	}
}

// streamVectors gives the vectors for chunks 1..n of dim, from seed.
func streamVectors(n, dim int, seed int64) map[uint64][]float32 {
	r := rand.New(rand.NewSource(seed))
	out := make(map[uint64][]float32, n)
	for id := uint64(1); id <= uint64(n); id++ {
		vec := make([]float32, dim)
		for k := range vec {
			vec[k] = r.Float32()*2 - 1
		}
		out[id] = vec
	}
	return out
}

// streamGone reports whether fillStreamIndex deletes the chunk: every seventh
// chunk, so the saved state has gaps.
func streamGone(id uint64) bool { return id%7 == 0 }

// fillStreamIndex upserts n vectors of dim with streamPayload payloads, then
// deletes the streamGone chunks.
func fillStreamIndex(t testing.TB, idx *index.HNSWIndex, n, dim int, seed int64) {
	t.Helper()
	ctx := context.Background()
	vectors := streamVectors(n, dim, seed)
	for id := uint64(1); id <= uint64(n); id++ {
		if err := idx.Upsert(ctx, vectors[id], streamPayload(id)); err != nil {
			t.Fatalf("Upsert(%d): %v", id, err)
		}
	}
	var gone []uint64
	for id := uint64(1); id <= uint64(n); id++ {
		if streamGone(id) {
			gone = append(gone, id)
		}
	}
	if err := idx.Delete(ctx, gone); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

// resave writes a loaded (clean) index to path. Load marks the index clean, so
// a plain Save is a no-op; an upsert and a delete of an unused chunk ID make it
// dirty and leave the state as it was.
func resave(t *testing.T, idx *index.HNSWIndex, path string) {
	t.Helper()
	ctx := context.Background()
	const unused = ^uint64(0)
	if err := idx.Upsert(ctx, []float32{1}, model.IndexPayload{ChunkID: unused}); err != nil {
		t.Fatalf("Upsert(unused): %v", err)
	}
	if err := idx.Delete(ctx, []uint64{unused}); err != nil {
		t.Fatalf("Delete(unused): %v", err)
	}
	if err := idx.Save(ctx, path); err != nil {
		t.Fatalf("Save(%s): %v", path, err)
	}
}

// streamState is the content of a streamed index file, decoded with the
// test's own copies of the stream types: maps, so gob's map order does not
// matter, and the stored vectors, not scores that stand for them.
type streamState struct {
	identity string
	vectors  map[uint64][]float32
	payloads map[uint64]model.IndexPayload
}

// decodeStream checks that path loads into an index, then decodes its entries.
func decodeStream(t *testing.T, path string) streamState {
	t.Helper()
	if err := index.NewHNSWIndex("").Load(context.Background(), path); err != nil {
		t.Fatalf("Load(%s): %v", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(streamMagic)) {
		t.Fatalf("%s is not a streamed index file", path)
	}
	dec := gob.NewDecoder(bytes.NewReader(raw[len(streamMagic):]))
	var h streamHeader
	if err := dec.Decode(&h); err != nil {
		t.Fatalf("header: %v", err)
	}
	st := streamState{identity: h.Identity, vectors: map[uint64][]float32{}, payloads: map[uint64]model.IndexPayload{}}
	for len(st.vectors) < h.Vectors {
		var b streamVectorBatch
		if err := dec.Decode(&b); err != nil {
			t.Fatalf("vector batch: %v", err)
		}
		for k, id := range b.IDs {
			st.vectors[id] = b.Vectors[k]
		}
	}
	for len(st.payloads) < h.Payloads {
		var b streamPayloadBatch
		if err := dec.Decode(&b); err != nil {
			t.Fatalf("payload batch: %v", err)
		}
		for k, id := range b.IDs {
			st.payloads[id] = b.Payloads[k]
		}
	}
	return st
}

// sameState fails unless the two index files hold the same identity, the
// same vectors coordinate for coordinate, and the same payloads.
func sameState(t *testing.T, a, b string) {
	t.Helper()
	sa, sb := decodeStream(t, a), decodeStream(t, b)
	if sa.identity != sb.identity {
		t.Fatalf("identity %q != %q", sa.identity, sb.identity)
	}
	if len(sa.vectors) == 0 {
		t.Fatalf("%s holds no vectors", a)
	}
	if !reflect.DeepEqual(sa.vectors, sb.vectors) {
		t.Fatalf("vectors differ between %s and %s", a, b)
	}
	if !reflect.DeepEqual(sa.payloads, sb.payloads) {
		t.Fatalf("payloads differ between %s and %s", a, b)
	}
}

func readStreamFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// The save writes the streamed format, and a load of it gives the same state:
// saving the loaded index again gives a file that loads to that state. 3000
// entries span several batches.
func TestHNSWIndex_StreamedSaveRoundTrip_1236(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	first := filepath.Join(dir, "first", index.TextIndexFileName)
	second := filepath.Join(dir, "second", index.TextIndexFileName)

	src := index.NewHNSWIndex(first)
	if err := src.Reset(ctx, "local|embed|8"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	fillStreamIndex(t, src, 3000, 8, 1)
	if err := src.Save(ctx, ""); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := readStreamFile(t, first)
	if !bytes.HasPrefix(saved, []byte(streamMagic)) {
		t.Fatalf("saved file does not start with the stream marker %q", streamMagic)
	}

	loaded := index.NewHNSWIndex("")
	if err := loaded.Load(ctx, first); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, _ := loaded.Identity(ctx); got != "local|embed|8" {
		t.Fatalf("identity after load = %q, want %q", got, "local|embed|8")
	}
	present, err := loaded.HasVectors(ctx, []uint64{1, 6, 7, 8, 2999, 3000})
	if err != nil {
		t.Fatalf("HasVectors: %v", err)
	}
	for _, id := range []uint64{1, 6, 7, 8, 2999, 3000} {
		if want := !streamGone(id); present[id] != want {
			t.Errorf("chunk %d present = %v, want %v", id, present[id], want)
		}
	}
	hits, err := loaded.Search(ctx, []float32{1, 0, 0, 0, 0, 0, 0, 0}, 5000, model.Filter{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if want := 3000 - 3000/7; len(hits) != want {
		t.Fatalf("hits after load = %d, want %d", len(hits), want)
	}
	for _, h := range hits {
		if !reflect.DeepEqual(h.Payload, streamPayload(h.ChunkID)) {
			t.Fatalf("payload of chunk %d changed in the round trip: %+v", h.ChunkID, h.Payload)
		}
	}

	resave(t, loaded, second)
	sameState(t, first, second)
}

// legacyV2Snapshot has the field names of the single gob value that a v2 file
// held before #1236. gob matches struct fields by name.
type legacyV2Snapshot struct {
	Vectors  map[uint64][]float32
	Payloads map[uint64]model.IndexPayload
	Identity string
}

// An index saved by an earlier version still loads, with no reindex, and the
// next save writes the streamed format with the same state.
func TestHNSWIndex_LoadsSingleValueV2File_1236(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const n, dim, seed = 1500, 4, 2

	// The same state in memory, saved in the streamed format, for comparison.
	want := index.NewHNSWIndex("")
	if err := want.Reset(ctx, "local|embed|4"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	fillStreamIndex(t, want, n, dim, seed)
	wantPath := filepath.Join(dir, "want", index.TextIndexFileName)
	if err := want.Save(ctx, wantPath); err != nil {
		t.Fatalf("Save(want): %v", err)
	}

	// The legacy file: one gob value with the same entries.
	legacy := legacyV2Snapshot{
		Vectors:  map[uint64][]float32{},
		Payloads: map[uint64]model.IndexPayload{},
		Identity: "local|embed|4",
	}
	for id, vec := range streamVectors(n, dim, seed) {
		if streamGone(id) {
			continue
		}
		legacy.Vectors[id] = vec
		legacy.Payloads[id] = streamPayload(id)
	}
	legacyPath := filepath.Join(dir, "legacy", index.TextIndexFileName)
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(legacy); err != nil {
		t.Fatalf("encode the legacy file: %v", err)
	}
	if err := os.WriteFile(legacyPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := index.NewHNSWIndex("")
	if err := loaded.Load(ctx, legacyPath); err != nil {
		t.Fatalf("Load(single-value v2 file): %v", err)
	}
	if got, _ := loaded.Identity(ctx); got != "local|embed|4" {
		t.Fatalf("identity after the legacy load = %q", got)
	}
	// A plain Save, with no mutation, rewrites the legacy file.
	upgraded := filepath.Join(dir, "upgraded", index.TextIndexFileName)
	if err := loaded.Save(ctx, upgraded); err != nil {
		t.Fatalf("Save after the legacy load: %v", err)
	}
	if !bytes.HasPrefix(readStreamFile(t, upgraded), []byte(streamMagic)) {
		t.Fatal("the save after a legacy load did not write the streamed format")
	}
	sameState(t, upgraded, wantPath)

	// Once rewritten, the index is clean again: the next plain Save writes nothing.
	again := filepath.Join(dir, "again", index.TextIndexFileName)
	if err := loaded.Save(ctx, again); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if _, err := os.Stat(again); !os.IsNotExist(err) {
		t.Fatalf("a clean index wrote a file on Save (stat err %v)", err)
	}
}

// These have the field names of the stream values; gob matches by name.
type streamHeader struct {
	Identity string
	Vectors  int
	Payloads int
}
type streamVectorBatch struct {
	IDs     []uint64
	Vectors [][]float32
}
type streamPayloadBatch struct {
	IDs      []uint64
	Payloads []model.IndexPayload
}

// craftedStream writes the marker, a header with the given counts, then values.
func craftedStream(t *testing.T, vectors, payloads int, values ...any) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString(streamMagic)
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(streamHeader{Identity: "x", Vectors: vectors, Payloads: payloads}); err != nil {
		t.Fatal(err)
	}
	for _, v := range values {
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

// A damaged streamed file fails the load with an error; it never loads part of
// the index as if it were whole.
func TestHNSWIndex_DamagedStreamFailsLoad_1236(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), index.TextIndexFileName)
	src := index.NewHNSWIndex(path)
	fillStreamIndex(t, src, 2500, 4, 3)
	if err := src.Save(ctx, ""); err != nil {
		t.Fatalf("Save: %v", err)
	}
	whole := readStreamFile(t, path)

	cases := []struct {
		name string
		data []byte
	}{
		{"truncated in the vectors", whole[:len(whole)/3]},
		{"truncated in the payloads", whole[:len(whole)-200]},
		{"marker only", []byte(streamMagic)},
	}
	cases = append(cases,
		struct {
			name string
			data []byte
		}{"data after the counted entries", craftedStream(t, 1, 0,
			streamVectorBatch{IDs: []uint64{1}, Vectors: [][]float32{{1}}},
			streamPayloadBatch{IDs: []uint64{1}, Payloads: []model.IndexPayload{{ChunkID: 1}}})},
		struct {
			name string
			data []byte
		}{"a chunk twice in one batch", craftedStream(t, 2, 0,
			streamVectorBatch{IDs: []uint64{1, 1}, Vectors: [][]float32{{1}, {2}}})},
		struct {
			name string
			data []byte
		}{"a chunk twice across batches", craftedStream(t, 0, 2,
			streamPayloadBatch{IDs: []uint64{3}, Payloads: []model.IndexPayload{{ChunkID: 3}}},
			streamPayloadBatch{IDs: []uint64{3}, Payloads: []model.IndexPayload{{ChunkID: 3}}})},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), index.TextIndexFileName)
			if err := os.WriteFile(p, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := index.NewHNSWIndex("").Load(ctx, p); err == nil {
				t.Fatal("Load of a damaged file returned no error")
			}
		})
	}
}

// peakHeapDuring reports the heap in use before f and the highest heap in use
// while f runs. The GC runs at a low percent, so garbage that f frees is
// collected soon and the samples follow the live heap. A sampler reads the
// heap every 100 µs; a buffer that a save or a load holds for the length of
// its write or read lasts many samples.
func peakHeapDuring(f func()) (base, peak uint64) {
	old := debug.SetGCPercent(5)
	defer debug.SetGCPercent(old)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, peak = ms.HeapAlloc, ms.HeapAlloc

	done := make(chan struct{})
	sampled := make(chan uint64)
	go func() {
		high := base
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			high = max(high, m.HeapAlloc)
			select {
			case <-done:
				sampled <- high
				return
			case <-time.After(100 * time.Microsecond):
			}
		}
	}()
	f()
	close(done)
	peak = max(peak, <-sampled)
	return base, peak
}

// A save holds far less than the vectors it writes, and a load holds little
// more than the vectors it keeps. Before #1236 a save held a copy of the
// vectors plus a gob buffer the size of the file, and a load held a buffer the
// size of the file on top of the vectors. The vectors have 1,024 dimensions,
// the size of common embedding models, so the vectors are most of the file.
func TestHNSWIndex_SaveAndLoadHoldNoFileSizedBuffer_1236(t *testing.T) {
	if testing.Short() {
		t.Skip("holds about 100 MB")
	}
	ctx := context.Background()
	const n, dim = 5000, 1024
	vectorBytes := uint64(n * dim * 4)
	path := filepath.Join(t.TempDir(), index.TextIndexFileName)
	idx := index.NewHNSWIndex(path)
	fillStreamIndex(t, idx, n, dim, 4)

	var saveErr error
	saveBase, savePeak := peakHeapDuring(func() { saveErr = idx.Save(ctx, "") })
	if saveErr != nil {
		t.Fatalf("Save: %v", saveErr)
	}
	loadedIdx := index.NewHNSWIndex("")
	var loadErr error
	loadBase, loadPeak := peakHeapDuring(func() { loadErr = loadedIdx.Load(ctx, path) })
	if loadErr != nil {
		t.Fatalf("Load: %v", loadErr)
	}
	saveExtra, loadExtra := savePeak-saveBase, loadPeak-loadBase
	t.Logf("vectors %d MB; the save added up to %d MB to the heap, the load up to %d MB", vectorBytes>>20, saveExtra>>20, loadExtra>>20)

	if saveExtra > vectorBytes/2 {
		t.Errorf("the save added %d bytes to the heap, more than half of the %d vector bytes: it copies the vectors or buffers the file", saveExtra, vectorBytes)
	}
	if loadExtra > vectorBytes*3/2 {
		t.Errorf("the load added %d bytes to the heap, more than 1.5 times the %d vector bytes it keeps: it buffers the file", loadExtra, vectorBytes)
	}
}
