//go:build race

package markdown

// maxParseAlloc is higher under -race, which makes allocations larger.
const maxParseAlloc = 2 << 30
