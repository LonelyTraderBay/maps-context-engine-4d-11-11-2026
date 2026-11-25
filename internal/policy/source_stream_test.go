package policy

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestCheckContentReaderMatchesWholeFilePolicy(t *testing.T) {
	s, err := NewScanner(12 << 20)
	if err != nil {
		t.Fatal(err)
	}
	marker := "TESTONLY" + strings.Repeat("Z", 20)
	cases := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"utf8-crlf", "dữ liệu\r\nGhi chú 😀"},
		{"synthetic-marker-across-boundaries", "api_key" + strings.Repeat(" ", 1<<18) + "=" + marker},
		{"synthetic-private-header", "some text\n-----BEGIN PRIVATE KEY-----\n"},
		{"invalid-text-before-matching", "\xff\npassword=" + marker},
		{"invalid-text-after-matching", "password=" + marker + "\x00"},
		{"normal-source-over-eight-mib", strings.Repeat("a source line\n", 700000)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := &singleByteReader{Reader: strings.NewReader(c.data)}
			want := s.CheckContent([]byte(c.data))
			if got := s.CheckContentReader(body); !errors.Is(got, want) {
				t.Fatalf("reader returned %v, whole-file policy returned %v", got, want)
			}
		})
	}
}

func TestCheckContentReaderHonorsBudgetAndInputErrors(t *testing.T) {
	scanner, err := NewScanner(16)
	if err != nil {
		t.Fatal(err)
	}
	if err := scanner.CheckContentReader(strings.NewReader(strings.Repeat("a", 17))); !errors.Is(err, ErrContentLimit) {
		t.Fatalf("size limit returned %v", err)
	}
	if err := scanner.CheckContentReader(strings.NewReader(strings.Repeat("a", 16))); err != nil {
		t.Fatalf("size at the limit returned %v", err)
	}
	readError := errors.New("test source read failed")
	if err := scanner.CheckContentReader(&sourceReadFailure{err: readError}); !errors.Is(err, readError) {
		t.Fatalf("read error returned %v", err)
	}
}

type singleByteReader struct{ io.Reader }

func (r *singleByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.Reader.Read(p)
}

type sourceReadFailure struct{ err error }

func (r *sourceReadFailure) Read([]byte) (int, error) { return 0, r.err }
