package inventory

import (
	"bufio"
	"context"
	"crypto/sha1" // Git SHA-1 object identity, separate from the source SHA-256.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

var (
	ErrRevisionInput       = errors.New("invalid revision inventory input")
	ErrRevisionTreeRecord  = errors.New("invalid Git revision tree record")
	ErrRevisionTreeChanged = errors.New("Git revision inventory checkpoint mismatch")
	ErrRevisionBlobChanged = errors.New("Git revision object bytes do not match inventory")
)

const (
	maxRevisionPageEntries = 256
	maxRevisionRecordBytes = 16 << 10
)

// RevisionTreeEntry identifies an entry from a pinned SHA-1 Git tree. The
// sequence is one-based in the stream's order. Gitlinks have size -1.
type RevisionTreeEntry struct {
	Sequence int64
	Path     string
	ObjectID string
	Mode     string
	Size     int64
}

type RevisionTreePage struct {
	Entries  []RevisionTreeEntry
	Complete bool
}

// RevisionTreeReader decodes bounded records from ls-tree -r -l -z
// --full-tree for one commit. The caller must authorize the Git object source,
// pin the revision and provide a transport that terminates when canceled.
type RevisionTreeReader struct {
	input    *bufio.Reader
	sequence int64
	failure  error
}

func NewRevisionTreeReader(input io.Reader) *RevisionTreeReader {
	r := new(RevisionTreeReader)
	if input != nil {
		r.input = bufio.NewReaderSize(input, maxRevisionRecordBytes)
	}
	return r
}

// ReadPage may return an empty final page when the tree ends at a page boundary.
func (r *RevisionTreeReader) ReadPage(ctx context.Context, limit int) (RevisionTreePage, error) {
	if r == nil || r.input == nil || ctx == nil || limit < 1 || limit > maxRevisionPageEntries {
		return RevisionTreePage{}, ErrRevisionInput
	}
	page := RevisionTreePage{Entries: make([]RevisionTreeEntry, 0, limit)}
	for len(page.Entries) < limit {
		entry, err := r.next(ctx)
		if err == io.EOF {
			page.Complete = true
			break
		}
		if err != nil {
			return RevisionTreePage{}, err
		}
		page.Entries = append(page.Entries, entry)
	}
	return page, nil
}

// ResumeAfter verifies the last committed entry while replaying the metadata
// stream from its start. It reads no blob contents and retains no skipped rows.
func (r *RevisionTreeReader) ResumeAfter(ctx context.Context, checkpoint RevisionTreeEntry) error {
	if r == nil || r.input == nil || ctx == nil || r.sequence != 0 || checkpoint.Sequence < 1 {
		return ErrRevisionInput
	}
	for {
		entry, err := r.next(ctx)
		if err == io.EOF {
			r.failure = ErrRevisionTreeChanged
			return r.failure
		}
		if err != nil {
			return err
		}
		if entry.Sequence == checkpoint.Sequence {
			if entry != checkpoint {
				r.failure = ErrRevisionTreeChanged
			}
			return r.failure
		}
	}
}

func (r *RevisionTreeReader) next(ctx context.Context) (RevisionTreeEntry, error) {
	if r.failure != nil {
		return RevisionTreeEntry{}, r.failure
	}
	if err := ctx.Err(); err != nil {
		r.failure = err
		return RevisionTreeEntry{}, err
	}
	record, err := r.input.ReadSlice(0)
	if err == io.EOF && len(record) == 0 {
		return RevisionTreeEntry{}, io.EOF
	}
	if err != nil || r.sequence == math.MaxInt64 {
		r.failure = errors.Join(ErrRevisionTreeRecord, err)
		return RevisionTreeEntry{}, r.failure
	}
	entry, err := parseRevisionTreeEntry(string(record[:len(record)-1]))
	if err != nil {
		r.failure = err
		return RevisionTreeEntry{}, err
	}
	r.sequence++
	entry.Sequence = r.sequence
	return entry, nil
}

func parseRevisionTreeEntry(record string) (RevisionTreeEntry, error) {
	header, path, found := strings.Cut(record, "\t")
	fields := strings.Fields(header)
	if !found || path == "" || len(fields) != 4 || !validSHA1(fields[2]) {
		return RevisionTreeEntry{}, ErrRevisionTreeRecord
	}
	entry := RevisionTreeEntry{Path: path, ObjectID: fields[2], Mode: fields[0]}
	switch entry.Mode {
	case "100644", "100755", "120000":
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if fields[1] != "blob" || err != nil || size < 0 {
			return RevisionTreeEntry{}, ErrRevisionTreeRecord
		}
		entry.Size = size
	case "160000":
		if fields[1] != "commit" || fields[3] != "-" {
			return RevisionTreeEntry{}, ErrRevisionTreeRecord
		}
		entry.Size = -1
	default:
		return RevisionTreeEntry{}, ErrRevisionTreeRecord
	}
	return entry, nil
}

func validSHA1(value string) bool {
	if len(value) != 2*sha1.Size || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

type RevisionBlob struct {
	Bytes  []byte
	SHA256 string
}

// ReadRevisionBlob checks one regular blob within the caller's file budget.
// The opener is bound to an approved Git object source and returns raw bytes.
// Source bytes are released only after identity, content and authority checks.
func ReadRevisionBlob(ctx context.Context, entry RevisionTreeEntry, maxBytes int, scanner *policy.Scanner,
	authorize func(context.Context, string) error, open func(context.Context, string) (io.ReadCloser, error)) (RevisionBlob, error) {
	if ctx == nil || scanner == nil || authorize == nil || open == nil || maxBytes <= 0 ||
		entry.Size < 0 || !validSHA1(entry.ObjectID) ||
		(entry.Mode != "100644" && entry.Mode != "100755") {
		return RevisionBlob{}, ErrRevisionInput
	}
	if err := ctx.Err(); err != nil {
		return RevisionBlob{}, err
	}
	if err := policy.CheckPath(entry.Path); err != nil {
		return RevisionBlob{}, err
	}
	if err := authorize(ctx, entry.Path); err != nil {
		return RevisionBlob{}, err
	}
	if entry.Size > int64(maxBytes) || entry.Size == math.MaxInt64 {
		return RevisionBlob{}, policy.ErrContentLimit
	}
	input, err := open(ctx, entry.ObjectID)
	if err != nil {
		return RevisionBlob{}, err
	}
	if input == nil {
		return RevisionBlob{}, ErrRevisionInput
	}
	data, err := io.ReadAll(io.LimitReader(input, entry.Size+1))
	if err := errors.Join(err, input.Close()); err != nil {
		return RevisionBlob{}, err
	}
	if int64(len(data)) != entry.Size {
		return RevisionBlob{}, ErrRevisionBlobChanged
	}
	objectHash := sha1.New()
	_, _ = fmt.Fprintf(objectHash, "blob %d\x00", entry.Size)
	_, _ = objectHash.Write(data)
	if hex.EncodeToString(objectHash.Sum(nil)) != entry.ObjectID {
		return RevisionBlob{}, ErrRevisionBlobChanged
	}
	if err := scanner.CheckContent(data); err != nil {
		return RevisionBlob{}, err
	}
	if err := authorize(ctx, entry.Path); err != nil {
		return RevisionBlob{}, err
	}
	if err := ctx.Err(); err != nil {
		return RevisionBlob{}, err
	}
	sum := sha256.Sum256(data)
	return RevisionBlob{Bytes: data, SHA256: hex.EncodeToString(sum[:])}, nil
}
