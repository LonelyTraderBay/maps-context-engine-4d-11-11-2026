// Package revisionscale creates reproducible source and an independent byte
// oracle for the native Git-revision benchmarks.
package revisionscale

import (
	"bytes"
	"context"
	"crypto/sha1" // Compare the generated Git blob identity with ls-tree.
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const Directory = "xl_fixture"

type File struct {
	Path, ObjectID, SHA256 string
	Bytes, Lines           int64
	Marker                 string
	MarkerStart            int64
}

// Write adds only a fresh fixture subtree. The caller supplies an isolated
// Git copy and performs the commit so the original copy is read-only.
func Write(ctx context.Context, target string, sourceBytes int64, smallFiles int, seed uint64) ([]File, error) {
	if !validSize(sourceBytes, smallFiles) {
		return nil, errors.New("invalid revision scale workload")
	}
	root := filepath.Join(target, Directory)
	if err := os.Mkdir(root, 0700); err != nil {
		return nil, err
	}
	return generate(ctx, sourceBytes, smallFiles, seed, func(file File, body []byte) error {
		abs := filepath.Join(target, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(body)
		return errors.Join(err, f.Close())
	})
}

const StreamRef = "refs/heads/maps-xl-fixture"

// StreamCommit emits one local fast-import commit. The caller passes the
// full parent OID from its authorized fixture clone.
func StreamCommit(ctx context.Context, writer io.Writer, parent string, sourceBytes int64, smallFiles int, seed uint64) ([]File, error) {
	if !validSize(sourceBytes, smallFiles) {
		return nil, errors.New("invalid revision scale workload")
	}
	if len(parent) != 2*sha1.Size {
		return nil, errors.New("fixture stream requires a full Git parent")
	}
	for _, c := range parent {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, errors.New("fixture stream requires a full Git parent")
		}
	}
	const identity = "Maps scale fixture <fixture@example.invalid>"
	const message = "Pinned Maps scale workload\n"
	date := time.Date(2026, time.November, 25, 0, 0, 0, 0, time.UTC).Unix()
	if _, err := fmt.Fprintf(writer, "commit %s\nauthor %s %d +0000\ncommitter %s %d +0000\ndata %d\n%sfrom %s\n",
		StreamRef, identity, date, identity, date, len(message), message, parent); err != nil {
		return nil, err
	}
	files, err := generate(ctx, sourceBytes, smallFiles, seed, func(file File, body []byte) error {
		if _, err := fmt.Fprintf(writer, "M 100644 inline %s\ndata %d\n", file.Path, len(body)); err != nil {
			return err
		}
		if _, err := writer.Write(body); err != nil {
			return err
		}
		_, err := io.WriteString(writer, "\n")
		return err
	})
	if err != nil {
		return nil, err
	}
	_, err = io.WriteString(writer, "\ndone\n")
	return files, err
}

func validSize(sourceBytes int64, smallFiles int) bool {
	return sourceBytes >= 4096 && smallFiles >= 0 && (smallFiles == 0 || sourceBytes/int64(smallFiles) >= 128)
}

func generate(ctx context.Context, sourceBytes int64, smallFiles int, seed uint64, emit func(File, []byte) error) ([]File, error) {
	sizes := []int64{257 << 10, 503 << 10, 811 << 10, 1139 << 10, 1703 << 10}
	words := make([][]byte, 1024)
	random := rand.New(rand.NewPCG(seed, seed^0xa42c19e127561aab))
	for i := range words {
		words[i] = strconv.AppendUint([]byte{'m'}, random.Uint64N(1<<32), 36)
	}
	var files []File
	for remaining := sourceBytes; remaining != 0; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		i := len(files)
		size := min(remaining, sizes[i%len(sizes)])
		if smallFiles > 0 {
			size = min(remaining, sourceBytes/int64(smallFiles))
			if i+1 == smallFiles {
				size = remaining
			}
		}
		if remaining-size < 128 && smallFiles == 0 {
			size = remaining
		}
		if size < 128 || size > 2<<20 {
			return nil, errors.New("fixture file exceeds the benchmark file budget")
		}
		marker := fmt.Sprintf("maps_probe_%06d", i)
		path := fmt.Sprintf("%s/p%05d/lib/sample_%07d.dart", Directory, i/64, i)
		body, offset := source(random, words, marker, i, int(size))
		h := sha1.New()
		_, _ = fmt.Fprintf(h, "blob %d\x00", len(body))
		_, _ = h.Write(body)
		file := File{Path: path, Bytes: size, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), ObjectID: fmt.Sprintf("%x", h.Sum(nil)),
			Lines: int64(bytes.Count(body, []byte{'\n'})), Marker: marker, MarkerStart: offset}
		if err := emit(file, body); err != nil {
			return nil, err
		}
		files = append(files, file)
		remaining -= size
	}
	return files, nil
}

func source(random *rand.Rand, words [][]byte, marker string, file, size int) ([]byte, int64) {
	const prefix = "// "
	body := make([]byte, 0, size)
	body = append(body, prefix...)
	offset := int64(len(body))
	body = append(body, marker...)
	body = append(body, '\n')
	body = fmt.Appendf(body, "int fixture%07d(int sample) => (%d + sample) %% 4096;\n", file, file%4096)
	for len(body)+90 < size {
		end := min(size-1, len(body)+60+int(random.Uint64N(360)))
		body = append(body, prefix...)
		for len(body)+12 < end {
			body = append(body, words[random.Uint64N(uint64(len(words)))]...)
			body = append(body, ' ')
		}
		body = append(body, '\n')
	}
	for len(body) < size-1 {
		body = append(body, ' ')
	}
	return append(body, '\n'), offset
}
