package inventory

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
)

var ErrRevisionObjectMissing = errors.New("pinned Git object is missing")

// RevisionBlobBatch frames a single sequential git cat-file --batch stream.
// Its caller owns process confinement, cancellation and the stream lifetime.
type RevisionBlobBatch struct {
	input    io.Writer
	output   *bufio.Reader
	borrowed bool
	failure  error
}

func NewRevisionBlobBatch(input io.Writer, output io.Reader) *RevisionBlobBatch {
	batch := &RevisionBlobBatch{input: input}
	if output != nil {
		batch.output = bufio.NewReaderSize(output, 1024)
	}
	return batch
}

func (b *RevisionBlobBatch) Open(ctx context.Context, oid string) (io.ReadCloser, error) {
	if b == nil || ctx == nil || b.input == nil || b.output == nil || !validSHA1(oid) || b.borrowed {
		return nil, ErrRevisionInput
	}
	if b.failure != nil {
		return nil, b.failure
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n, err := io.WriteString(b.input, oid+"\n"); err != nil || n != len(oid)+1 {
		return nil, b.fail(err)
	}
	raw, err := b.output.ReadSlice('\n')
	if err != nil {
		return nil, b.fail(err)
	}
	header := string(raw[:len(raw)-1])
	if header == oid+" missing" {
		return nil, ErrRevisionObjectMissing
	}
	fields := strings.Split(header, " ")
	if len(fields) != 3 || fields[0] != oid || fields[1] != "blob" {
		return nil, b.fail(nil)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || size < 0 || fields[2] != strconv.FormatInt(size, 10) {
		return nil, b.fail(err)
	}
	b.borrowed = true
	return &revisionBatchBlob{batch: b, ctx: ctx, remaining: size}, nil
}

func (b *RevisionBlobBatch) fail(err error) error {
	b.failure = errors.Join(ErrRevisionBlobChanged, err)
	return b.failure
}

type revisionBatchBlob struct {
	batch     *RevisionBlobBatch
	ctx       context.Context
	remaining int64
	closed    bool
}

func (r *revisionBatchBlob) Read(out []byte) (int, error) {
	if r.closed {
		return 0, io.ErrClosedPipe
	}
	if r.batch.failure != nil {
		return 0, r.batch.failure
	}
	if err := r.ctx.Err(); err != nil {
		return 0, r.batch.fail(err)
	}
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n, err := r.batch.output.Read(out[:min(r.remaining, int64(len(out)))])
	r.remaining -= int64(n)
	if err != nil {
		return n, r.batch.fail(err)
	}
	return n, nil
}

func (r *revisionBatchBlob) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.batch.borrowed = false
	if r.batch.failure != nil {
		return r.batch.failure
	}
	if r.remaining != 0 {
		return r.batch.fail(io.ErrUnexpectedEOF)
	}
	if err := r.ctx.Err(); err != nil {
		return r.batch.fail(err)
	}
	if end, err := r.batch.output.ReadByte(); err != nil || end != '\n' {
		return r.batch.fail(err)
	}
	return nil
}
