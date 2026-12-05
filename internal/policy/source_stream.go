package policy

import (
	"bufio"
	"io"
	"unicode/utf8"
)

// CheckContentReader applies the same policy as CheckContent without retaining
// the source. The caller must bind the stream to the approved source identity.
func (s *Scanner) CheckContentReader(input io.Reader) error {
	if s == nil || s.maxBytes <= 0 || input == nil {
		return ErrContentLimit
	}
	// Read one extra byte so a complete file at the budget is accepted.
	source := checkedSourceRunes{
		input: bufio.NewReader(io.LimitReader(input, int64(s.maxBytes)+1)),
	}
	blocked := s.indicator.MatchReader(&source)
	// The regexp can stop early. Finish validation so length and invalid text
	// still take precedence over the sensitive-content result.
	for source.err == nil {
		_, _, _ = source.ReadRune()
	}
	if source.bytes > int64(s.maxBytes) {
		return ErrContentLimit
	}
	if source.err != io.EOF {
		return source.err
	}
	if source.invalid {
		return ErrInvalidText
	}
	if blocked {
		return ErrSecretBlocked
	}
	return nil
}

type checkedSourceRunes struct {
	input   *bufio.Reader
	bytes   int64
	invalid bool
	err     error
}

func (s *checkedSourceRunes) ReadRune() (rune, int, error) {
	if s.err != nil {
		return 0, 0, s.err
	}
	r, size, err := s.input.ReadRune()
	s.bytes += int64(size)
	s.invalid = s.invalid || size != 0 && (r == 0 || r == utf8.RuneError && size == 1)
	s.err = err
	return r, size, err
}
