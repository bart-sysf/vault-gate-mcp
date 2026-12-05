package writer

import (
	"bytes"
	"errors"
	"fmt"
)

// ErrNoMatch is an edit whose old_text does not occur in the note.
var ErrNoMatch = errors.New("writer: old_text not found")

// AmbiguousError is an edit whose old_text matches more than once.
type AmbiguousError struct{ Count int }

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("writer: old_text matches %d times", e.Count)
}

// AppendContent returns current followed by text. A newline is inserted
// first when current is non-empty and does not end with one.
func AppendContent(current, text []byte) []byte {
	out := make([]byte, 0, len(current)+1+len(text))
	out = append(out, current...)
	if len(current) > 0 && current[len(current)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, text...)
}

// EditContent replaces the single occurrence of oldText in current with
// newText. Matching is byte-exact and counts overlapping occurrences. It
// returns ErrNoMatch or an *AmbiguousError when oldText does not occur
// exactly once.
func EditContent(current []byte, oldText, newText string) ([]byte, error) {
	old := []byte(oldText)
	first, count := -1, 0
	for start := 0; start <= len(current); {
		i := bytes.Index(current[start:], old)
		if i < 0 {
			break
		}
		if first < 0 {
			first = start + i
		}
		count++
		start += i + 1
	}
	switch {
	case count == 0:
		return nil, ErrNoMatch
	case count > 1:
		return nil, &AmbiguousError{Count: count}
	}
	out := make([]byte, 0, len(current)-len(old)+len(newText))
	out = append(out, current[:first]...)
	out = append(out, newText...)
	return append(out, current[first+len(old):]...), nil
}
