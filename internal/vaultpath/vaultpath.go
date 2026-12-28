// Package vaultpath classifies object keys and validates and matches the glob
// patterns used by mirror exclusions and client permissions.
//
// Paths and patterns use "/" as the separator and are compared byte for byte:
// matching is case-sensitive and applies no Unicode normalization. The one
// exception is policy, which also matches deny patterns on folded forms (see
// Fold), so that a case or normalization variant cannot slip past a denial.
package vaultpath

import (
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Class is the result of classifying a vault-relative key.
type Class int

const (
	// Eligible keys are mirrored and indexed.
	Eligible Class = iota
	// Excluded keys are ignored silently.
	Excluded
	// InvalidPath keys are skipped and reported.
	InvalidPath
)

func (c Class) String() string {
	switch c {
	case Eligible:
		return "eligible"
	case Excluded:
		return "excluded"
	case InvalidPath:
		return "invalid_path"
	}
	return "unknown"
}

// MaxSegmentBytes is the longest allowed path segment.
const MaxSegmentBytes = 255

// MaxPathBytes is the longest allowed path: an S3 object key is no longer.
const MaxPathBytes = 1024

var (
	// ErrInvalidPattern is returned by ValidatePattern.
	ErrInvalidPattern = errors.New("vaultpath: invalid pattern")
	// ErrInvalidPath is returned by CheckPath.
	ErrInvalidPath = errors.New("vaultpath: invalid path")
)

// ValidatePattern reports whether p is a usable glob pattern: relative,
// without "\", control characters, empty, "." or ".." segments, with "**"
// only as a whole segment, and with valid path.Match syntax in every segment.
func ValidatePattern(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || !utf8.ValidString(p) || hasBackslashOrControl(p) {
		return ErrInvalidPattern
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return ErrInvalidPattern
		case seg == "**":
			continue
		case strings.Contains(seg, "**"):
			return ErrInvalidPattern
		}
		if _, err := path.Match(seg, ""); err != nil {
			return ErrInvalidPattern
		}
	}
	return nil
}

// Match reports whether pattern matches p or any ancestor folder of p. A "**"
// segment matches zero or more whole segments; every other segment is matched
// against one path segment with path.Match. The pattern is assumed valid.
func Match(pattern, p string) bool {
	ps := strings.Split(pattern, "/")
	ss := strings.Split(p, "/")
	for k := 1; k <= len(ss); k++ {
		if matchSegs(ps, ss[:k]) {
			return true
		}
	}
	return false
}

func matchSegs(ps, ss []string) bool {
	if len(ps) == 0 {
		return len(ss) == 0
	}
	if ps[0] == "**" {
		for i := 0; i <= len(ss); i++ {
			if matchSegs(ps[1:], ss[i:]) {
				return true
			}
		}
		return false
	}
	if len(ss) == 0 {
		return false
	}
	ok, err := path.Match(ps[0], ss[0])
	return err == nil && ok && matchSegs(ps[1:], ss[1:])
}

// MatchAny reports whether any of patterns matches p.
func MatchAny(patterns []string, p string) bool {
	for _, pat := range patterns {
		if Match(pat, p) {
			return true
		}
	}
	return false
}

// CheckPath reports whether rel is a usable vault path: valid UTF-8, without
// "\" or control characters, without empty segments, with no segment longer
// than MaxSegmentBytes, and no longer than MaxPathBytes in total.
func CheckPath(rel string) error {
	if len(rel) > MaxPathBytes {
		return ErrInvalidPath
	}
	if !utf8.ValidString(rel) || hasBackslashOrControl(rel) {
		return ErrInvalidPath
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || len(seg) > MaxSegmentBytes {
			return ErrInvalidPath
		}
	}
	return nil
}

// Classify applies the key rules in order: folder markers, dot segments,
// non-Markdown names, invalid paths, then exclusion patterns. Size limits are
// the caller's concern.
func Classify(rel string, exclude []string) Class {
	if rel == "" || strings.HasSuffix(rel, "/") {
		return Excluded
	}
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return Excluded
		}
	}
	if !strings.HasSuffix(rel, ".md") {
		return Excluded
	}
	if CheckPath(rel) != nil {
		return InvalidPath
	}
	if MatchAny(exclude, rel) {
		return Excluded
	}
	return Eligible
}

func hasBackslashOrControl(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// Fold returns the form used for fail-closed deny matching: lowercased, then
// NFC-normalized.
func Fold(s string) string { return norm.NFC.String(strings.ToLower(s)) }
