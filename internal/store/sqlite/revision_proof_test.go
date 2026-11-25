package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"testing"
)

func TestRevisionProofReadsOnlyRequiredBlocks(t *testing.T) {
	ctx := context.Background()
	// More than 128 leaves forces proof verification across two levels.
	data := make([]byte, 130*revisionDataBlock+137)
	copy(data[len(data)-137:], "trailing bytes")
	layout, err := newRevisionProofLayout(int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	tree := &revisionProofTestFile{data: make([]byte, layout.proofSize)}
	file := &revisionProofTestFile{data: data}
	digest, err := buildRevisionProof(ctx, file, tree, layout)
	if err != nil {
		t.Fatal(err)
	}

	for _, offset := range []int64{7, int64(len(data) - 137)} {
		reader := revisionVerifiedReader{source: file, proof: tree, layout: layout, expected: digest}
		file.read, tree.read = 0, 0
		out := make([]byte, 14)
		if _, err := reader.ReadAt(out, offset); err != nil || !bytes.Equal(out, data[offset:offset+14]) {
			t.Fatalf("read at %d: %q, %v", offset, out, err)
		}
		if file.read > revisionDataBlock || tree.read != 2*revisionProofBlock {
			t.Fatalf("read at %d used %d source bytes and %d proof bytes", offset, file.read, tree.read)
		}
	}

	out := make([]byte, 20)
	reader := revisionVerifiedReader{source: file, proof: tree, layout: layout, expected: digest}
	data[len(data)-1] ^= 1
	if n, err := reader.ReadAt(out, int64(len(data)-137)); n != 0 || !errors.Is(err, ErrStoreRecoveryRequired) {
		t.Fatalf("damaged source: %d, %v", n, err)
	}
	data[len(data)-1] ^= 1
	tree.data[revisionProofBlock] ^= 1
	if n, err := reader.ReadAt(out, int64(len(data)-137)); n != 0 || !errors.Is(err, ErrStoreRecoveryRequired) {
		t.Fatalf("damaged proof: %d, %v", n, err)
	}
	reader.expected = sha256.Sum256([]byte("other generation"))
	if n, err := reader.ReadAt(out, 0); n != 0 || !errors.Is(err, ErrStoreRecoveryRequired) {
		t.Fatalf("wrong published proof: %d, %v", n, err)
	}
}

type revisionProofTestFile struct {
	data []byte
	read int
}

func (f *revisionProofTestFile) ReadAt(out []byte, offset int64) (int, error) {
	n, err := bytes.NewReader(f.data).ReadAt(out, offset)
	f.read += n
	return n, err
}

func (f *revisionProofTestFile) WriteAt(from []byte, offset int64) (int, error) {
	n := copy(f.data[offset:], from)
	if n != len(from) {
		return n, io.ErrShortWrite
	}
	return n, nil
}
