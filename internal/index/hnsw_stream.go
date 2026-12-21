package index

import (
	"bufio"
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/elsefind/dir2mcp/internal/model"
)

// The streamed snapshot format (issue #1236).
//
// The earlier v2 file is one gob value (hnswSnapshot). gob builds a whole
// message in memory before it writes it, and it reads a whole message into
// memory before it decodes it, so a save and a load each held a buffer the
// size of the file, and the save also held a full copy of the vectors. On a
// large index that added several GB at each autosave.
//
// The streamed file starts with hnswStreamMagic in raw bytes. A gob stream
// follows: one hnswStreamHeader, then the vector batches, then the payload
// batches. Each gob value holds at most hnswStreamBatchSize entries, so the
// buffers stay small. Entries are written in chunk ID order. Load still
// reads a single-value v2 file, so an upgrade needs no reindex; the next save
// writes the streamed format.
var hnswStreamMagic = []byte("D2MHNS1\n")

// hnswStreamBatchSize is the number of entries in one gob value. With
// embedding vectors of about 1,000 dimensions a batch is about 1 MB, so the
// encoder and decoder buffers stay near that size.
const hnswStreamBatchSize = 256

// hnswStreamHeader gives the identity and the number of entries that follow.
type hnswStreamHeader struct {
	Identity string
	Vectors  int
	Payloads int
}

// hnswVectorBatch holds consecutive vector entries.
type hnswVectorBatch struct {
	IDs     []uint64
	Vectors [][]float32
}

// hnswPayloadBatch holds consecutive payload entries.
type hnswPayloadBatch struct {
	IDs      []uint64
	Payloads []model.IndexPayload
}

// hnswSaveView is the state that a save writes. The vector slices are the
// stored slices, not copies: a stored vector is never changed in place
// (Upsert stores a private copy, Delete removes the key, Load and Reset
// replace the map), so sharing them with a running save is safe.
type hnswSaveView struct {
	identity string
	vectors  []hnswVectorEntry
	payloads []hnswPayloadEntry
}

type hnswVectorEntry struct {
	id  uint64
	vec []float32
}

type hnswPayloadEntry struct {
	id      uint64
	payload model.IndexPayload
}

// sortByID puts the entries in chunk ID order.
func (v *hnswSaveView) sortByID() {
	sort.Slice(v.vectors, func(a, b int) bool { return v.vectors[a].id < v.vectors[b].id })
	sort.Slice(v.payloads, func(a, b int) bool { return v.payloads[a].id < v.payloads[b].id })
}

// writeHNSWStream writes view to w in the streamed format.
func writeHNSWStream(w io.Writer, view hnswSaveView) error {
	bw := bufio.NewWriterSize(w, 1<<20)
	if _, err := bw.Write(hnswStreamMagic); err != nil {
		return err
	}
	enc := gob.NewEncoder(bw)
	if err := enc.Encode(hnswStreamHeader{
		Identity: view.identity,
		Vectors:  len(view.vectors),
		Payloads: len(view.payloads),
	}); err != nil {
		return err
	}
	vb := hnswVectorBatch{
		IDs:     make([]uint64, 0, hnswStreamBatchSize),
		Vectors: make([][]float32, 0, hnswStreamBatchSize),
	}
	for start := 0; start < len(view.vectors); start += hnswStreamBatchSize {
		end := min(start+hnswStreamBatchSize, len(view.vectors))
		vb.IDs, vb.Vectors = vb.IDs[:0], vb.Vectors[:0]
		for _, e := range view.vectors[start:end] {
			vb.IDs = append(vb.IDs, e.id)
			vb.Vectors = append(vb.Vectors, e.vec)
		}
		if err := enc.Encode(vb); err != nil {
			return err
		}
	}
	pb := hnswPayloadBatch{
		IDs:      make([]uint64, 0, hnswStreamBatchSize),
		Payloads: make([]model.IndexPayload, 0, hnswStreamBatchSize),
	}
	for start := 0; start < len(view.payloads); start += hnswStreamBatchSize {
		end := min(start+hnswStreamBatchSize, len(view.payloads))
		pb.IDs, pb.Payloads = pb.IDs[:0], pb.Payloads[:0]
		for _, e := range view.payloads[start:end] {
			pb.IDs = append(pb.IDs, e.id)
			pb.Payloads = append(pb.Payloads, e.payload)
		}
		if err := enc.Encode(pb); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// readHNSWSnapshot reads a snapshot in the streamed format, or in the earlier
// single-value v2 format when the file does not start with hnswStreamMagic.
// legacy reports the earlier format, so the index can rewrite the file.
func readHNSWSnapshot(r io.Reader) (hnswSnapshot, bool, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	head, err := br.Peek(len(hnswStreamMagic))
	if err != nil || !bytes.Equal(head, hnswStreamMagic) {
		// The single-value v2 format. A file shorter than the marker also
		// comes here, and gob reports it as before.
		var snapshot hnswSnapshot
		if err := gob.NewDecoder(br).Decode(&snapshot); err != nil {
			return hnswSnapshot{}, false, err
		}
		return snapshot, true, nil
	}
	if _, err := br.Discard(len(hnswStreamMagic)); err != nil {
		return hnswSnapshot{}, false, err
	}
	snapshot, err := readHNSWStream(gob.NewDecoder(br))
	if err != nil {
		return hnswSnapshot{}, false, err
	}
	// The header counts every entry. Anything after them means the header
	// understates the file, and the load would drop entries.
	if _, err := br.Peek(1); err != io.EOF {
		if err == nil {
			return hnswSnapshot{}, false, errors.New("index file has data after the entries its header counts")
		}
		return hnswSnapshot{}, false, err
	}
	return snapshot, false, nil
}

// maxHNSWStreamMapHint bounds the map size hint from a header, so a damaged
// header cannot cause one huge allocation before any entry is read.
const maxHNSWStreamMapHint = 1 << 20

func readHNSWStream(dec *gob.Decoder) (hnswSnapshot, error) {
	var header hnswStreamHeader
	if err := dec.Decode(&header); err != nil {
		return hnswSnapshot{}, fmt.Errorf("read the index header: %w", err)
	}
	if header.Vectors < 0 || header.Payloads < 0 {
		return hnswSnapshot{}, fmt.Errorf("index header has a negative count (%d vectors, %d payloads)", header.Vectors, header.Payloads)
	}
	vectors, err := readHNSWVectorBatches(dec, header.Vectors)
	if err != nil {
		return hnswSnapshot{}, err
	}
	payloads, err := readHNSWPayloadBatches(dec, header.Payloads)
	if err != nil {
		return hnswSnapshot{}, err
	}
	return hnswSnapshot{Vectors: vectors, Payloads: payloads, Identity: header.Identity}, nil
}

// readHNSWVectorBatches reads vector batches until count entries are read.
// A batch that is empty, uneven or past count, or a chunk ID read twice, is
// an error.
func readHNSWVectorBatches(dec *gob.Decoder, count int) (map[uint64][]float32, error) {
	vectors := make(map[uint64][]float32, min(count, maxHNSWStreamMapHint))
	for read := 0; read < count; {
		var batch hnswVectorBatch
		if err := dec.Decode(&batch); err != nil {
			return nil, fmt.Errorf("read the index vectors after %d of %d: %w", read, count, err)
		}
		if len(batch.IDs) == 0 || len(batch.IDs) != len(batch.Vectors) || read+len(batch.IDs) > count {
			return nil, errors.New("index vector batch does not match the header")
		}
		for k, id := range batch.IDs {
			if _, dup := vectors[id]; dup {
				return nil, fmt.Errorf("index vectors hold chunk %d twice", id)
			}
			vectors[id] = batch.Vectors[k]
		}
		read += len(batch.IDs)
	}
	return vectors, nil
}

// readHNSWPayloadBatches reads payload batches until count entries are read.
// A batch that is empty, uneven or past count, or a chunk ID read twice, is
// an error.
func readHNSWPayloadBatches(dec *gob.Decoder, count int) (map[uint64]model.IndexPayload, error) {
	payloads := make(map[uint64]model.IndexPayload, min(count, maxHNSWStreamMapHint))
	for read := 0; read < count; {
		var batch hnswPayloadBatch
		if err := dec.Decode(&batch); err != nil {
			return nil, fmt.Errorf("read the index payloads after %d of %d: %w", read, count, err)
		}
		if len(batch.IDs) == 0 || len(batch.IDs) != len(batch.Payloads) || read+len(batch.IDs) > count {
			return nil, errors.New("index payload batch does not match the header")
		}
		for k, id := range batch.IDs {
			if _, dup := payloads[id]; dup {
				return nil, fmt.Errorf("index payloads hold chunk %d twice", id)
			}
			payloads[id] = batch.Payloads[k]
		}
		read += len(batch.IDs)
	}
	return payloads, nil
}
