package sqlite

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"sync"
)

const revisionDataBlock = 64 << 10
const revisionProofBlock = 4 << 10
const revisionProofFanout = revisionProofBlock / sha256.Size

type revisionProofLevel struct {
	offset, blocks int64
}

// The sidecar stores whole proof blocks from leaves to root. Each 4 KiB
// block contains 128 SHA-256 values with zero padding at the right edge.
type revisionProofLayout struct {
	sourceSize, proofSize int64
	levels                []revisionProofLevel
}

func newRevisionProofLayout(size int64) (revisionProofLayout, error) {
	if size < 100 {
		return revisionProofLayout{}, ErrProfileInput
	}
	layout := revisionProofLayout{sourceSize: size}
	hashes := 1 + (size-1)/revisionDataBlock
	for {
		blocks := 1 + (hashes-1)/revisionProofFanout
		layout.levels = append(layout.levels, revisionProofLevel{offset: layout.proofSize, blocks: blocks})
		layout.proofSize += blocks * revisionProofBlock
		if blocks == 1 {
			return layout, nil
		}
		hashes = blocks
	}
}

type revisionProofFile interface {
	io.ReaderAt
	io.WriterAt
}

// The owner builds the sidecar sequentially once with both inputs held.
// Its return value must be synced and authenticated by the owner head.
func buildRevisionProof(ctx context.Context, source io.ReaderAt, proof revisionProofFile, layout revisionProofLayout) ([sha256.Size]byte, error) {
	var block [revisionProofBlock]byte
	scratch := make([]byte, revisionDataBlock)
	var root [sha256.Size]byte
	input, inputSize, inputBlock, inputStart := source, layout.sourceSize, int64(revisionDataBlock), int64(0)
	for _, level := range layout.levels {
		inputBlocks := 1 + (inputSize-1)/inputBlock
		for i := int64(0); i < level.blocks; i++ {
			clear(block[:])
			for slot := int64(0); slot < revisionProofFanout; slot++ {
				number := i*revisionProofFanout + slot
				if number >= inputBlocks {
					break
				}
				start := number * inputBlock
				data := scratch[:min(inputBlock, inputSize-start)]
				if err := readLogicalAt(ctx, input, data, inputStart+start); err != nil {
					return root, err
				}
				digest := sha256.Sum256(data)
				copy(block[slot*sha256.Size:], digest[:])
			}
			count, err := proof.WriteAt(block[:], level.offset+i*revisionProofBlock)
			if err != nil {
				return root, err
			}
			if count != len(block) {
				return root, io.ErrShortWrite
			}
		}
		input, inputSize, inputBlock, inputStart = proof, level.blocks*revisionProofBlock, revisionProofBlock, level.offset
	}
	return sha256.Sum256(block[:]), ctx.Err()
}

type revisionVerifiedReader struct {
	source, proof io.ReaderAt
	layout        revisionProofLayout
	expected      [sha256.Size]byte

	mu                    sync.Mutex
	block                 []byte
	cachedIndex           int64
	dataBytes, proofBytes int64
}

func (r *revisionVerifiedReader) ReadAt(out []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, ErrProfileInput
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for len(out) > 0 {
		if offset >= r.layout.sourceSize {
			return n, io.EOF
		}
		number := offset / revisionDataBlock
		if r.block == nil || r.cachedIndex != number {
			if err := r.load(number); err != nil {
				return n, err
			}
		}
		count := copy(out, r.block[offset%revisionDataBlock:])
		offset += int64(count)
		n += count
		out = out[count:]
	}
	return n, nil
}

func (r *revisionVerifiedReader) load(number int64) error {
	var proofBlock [revisionProofBlock]byte
	var slots [8]int64 // At most seven levels for an int64-sized file.
	entry := number
	for i := range r.layout.levels {
		slots[i] = entry
		entry /= revisionProofFanout
	}
	expected := r.expected
	for i := len(r.layout.levels) - 1; i >= 0; i-- {
		slot := slots[i]
		offset := r.layout.levels[i].offset + (slot/revisionProofFanout)*revisionProofBlock
		n, err := r.proof.ReadAt(proofBlock[:], offset)
		r.proofBytes += int64(n)
		if err != nil || n != len(proofBlock) || sha256.Sum256(proofBlock[:]) != expected {
			return errors.Join(ErrStoreRecoveryRequired, err)
		}
		start := (slot % revisionProofFanout) * sha256.Size
		copy(expected[:], proofBlock[start:start+sha256.Size])
	}

	start := number * revisionDataBlock
	if r.block == nil {
		r.block = make([]byte, revisionDataBlock)
	}
	block := r.block[:min(revisionDataBlock, r.layout.sourceSize-start)]
	n, err := r.source.ReadAt(block, start)
	r.dataBytes += int64(n)
	r.block = nil // Never keep a cache entry after verification fails.
	if err != nil || n != len(block) || sha256.Sum256(block) != expected {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	r.block, r.cachedIndex = block, number
	return nil
}
