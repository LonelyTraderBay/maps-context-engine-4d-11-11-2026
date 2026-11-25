package inventory

import (
	"context"
	"crypto/sha1" // Git object identity.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

const revisionSourceChunkBytes = 1 << 20

// StreamRevisionBlob checks Git identity and content policy before admitting
// any bytes. The caller supplies a private proof spool and an object opener
// bound to an approved source. The spool holds only one digest per MiB.
// Callback data is valid until the callback returns.
func StreamRevisionBlob(ctx context.Context, entry RevisionTreeEntry, maxBytes int, scanner *policy.Scanner,
	authorize func(context.Context, string) error, open func(context.Context, string) (io.ReadCloser, error),
	proof io.ReadWriteSeeker, accept func(string, int64, []byte) error,
) error {
	if ctx == nil || scanner == nil || authorize == nil || open == nil || proof == nil || accept == nil ||
		maxBytes <= 0 || entry.Size < 0 || !validSHA1(entry.ObjectID) ||
		(entry.Mode != "100644" && entry.Mode != "100755") {
		return ErrRevisionInput
	}
	if err := errors.Join(ctx.Err(), policy.CheckPath(entry.Path)); err != nil {
		return err
	}
	if err := authorize(ctx, entry.Path); err != nil {
		return err
	}
	if entry.Size > int64(maxBytes) || entry.Size == math.MaxInt64 {
		return policy.ErrContentLimit
	}
	if pos, err := proof.Seek(0, io.SeekStart); err != nil || pos != 0 {
		return errors.Join(ErrRevisionBlobChanged, err)
	}
	first, err := open(ctx, entry.ObjectID)
	if err != nil || first == nil {
		return errors.Join(ErrRevisionInput, err)
	}
	object := sha1.New()
	_, _ = fmt.Fprintf(object, "blob %d\x00", entry.Size)
	file := sha256.New()
	parts := revisionChunkProofWriter{ctx: ctx, proof: proof, chunk: sha256.New()}
	err = scanner.CheckContentReader(io.TeeReader(io.LimitReader(first, entry.Size+1), io.MultiWriter(object, file, &parts)))
	if err := errors.Join(err, first.Close()); err != nil {
		return err
	}
	if parts.processed != entry.Size || hex.EncodeToString(object.Sum(nil)) != entry.ObjectID {
		return ErrRevisionBlobChanged
	}
	if parts.inChunk != 0 {
		if err := parts.finishChunk(); err != nil {
			return err
		}
	}
	if err := errors.Join(ctx.Err(), authorize(ctx, entry.Path)); err != nil {
		return err
	}
	if pos, err := proof.Seek(0, io.SeekStart); err != nil || pos != 0 {
		return errors.Join(ErrRevisionBlobChanged, err)
	}
	second, err := open(ctx, entry.ObjectID)
	if err != nil || second == nil {
		return errors.Join(ErrRevisionInput, err)
	}
	fileSHA := hex.EncodeToString(file.Sum(nil))
	return errors.Join(replayRevisionBlob(ctx, entry, fileSHA, authorize, second, proof, accept), second.Close())
}

type revisionChunkProofWriter struct {
	ctx       context.Context
	proof     io.Writer
	chunk     hash.Hash
	inChunk   int
	processed int64
}

func (w *revisionChunkProofWriter) Write(data []byte) (int, error) {
	done := 0
	for len(data) != 0 {
		if err := w.ctx.Err(); err != nil {
			return done, err
		}
		n := min(len(data), revisionSourceChunkBytes-w.inChunk)
		_, _ = w.chunk.Write(data[:n])
		w.inChunk += n
		w.processed += int64(n)
		done += n
		data = data[n:]
		if w.inChunk == revisionSourceChunkBytes {
			if err := w.finishChunk(); err != nil {
				return done, err
			}
		}
	}
	return done, nil
}

func (w *revisionChunkProofWriter) finishChunk() error {
	n, err := w.proof.Write(w.chunk.Sum(nil))
	if err != nil {
		return err
	}
	if n != sha256.Size {
		return io.ErrShortWrite
	}
	w.chunk.Reset()
	w.inChunk = 0
	return nil
}

func replayRevisionBlob(ctx context.Context, entry RevisionTreeEntry, fileSHA string, authorize func(context.Context, string) error,
	source, proof io.Reader, accept func(string, int64, []byte) error,
) error {
	chunk := make([]byte, min(revisionSourceChunkBytes, entry.Size))
	for offset := int64(0); ; {
		if err := errors.Join(ctx.Err(), authorize(ctx, entry.Path)); err != nil {
			return err
		}
		raw := chunk[:min(int64(len(chunk)), entry.Size-offset)]
		if len(raw) != 0 {
			if _, err := io.ReadFull(source, raw); err != nil {
				return errors.Join(ErrRevisionBlobChanged, err)
			}
			var expected [sha256.Size]byte
			if _, err := io.ReadFull(proof, expected[:]); err != nil || sha256.Sum256(raw) != expected {
				return errors.Join(ErrRevisionBlobChanged, err)
			}
		}
		next := offset + int64(len(raw))
		if next == entry.Size {
			var extra [1]byte
			if n, err := io.ReadFull(source, extra[:]); n != 0 || err != io.EOF {
				return errors.Join(ErrRevisionBlobChanged, err)
			}
		}
		if err := errors.Join(ctx.Err(), authorize(ctx, entry.Path)); err != nil {
			return err
		}
		if err := accept(fileSHA, offset, raw); err != nil {
			return err
		}
		if next == entry.Size {
			return errors.Join(ctx.Err(), authorize(ctx, entry.Path))
		}
		offset = next
	}
}
