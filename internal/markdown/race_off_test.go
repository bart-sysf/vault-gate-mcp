//go:build !race

package markdown

// maxParseAlloc is the most Parse may allocate for a note of 1 MiB.
const maxParseAlloc = 256 << 20
