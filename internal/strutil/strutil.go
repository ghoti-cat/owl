// Package strutil provides shared string coalescing and slice/set normalization helpers.
package strutil

import "strings"

// FirstNonEmptyTrimmed returns the first value in vals that is non-empty after
// trimming whitespace, or "" if all values are blank.
func FirstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// NormalizeSlice trims each string in in, optionally lowercases it, drops empty
// entries, and removes duplicates while preserving first-seen order.
// Always returns a non-nil slice.
func NormalizeSlice(in []string, lower bool) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, item := range in {
		v := strings.TrimSpace(item)
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// NormalizeSet trims each string in in, optionally lowercases it, drops empty
// entries, and returns the resulting set.
func NormalizeSet(in []string, lower bool) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, item := range in {
		v := strings.TrimSpace(item)
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" {
			continue
		}
		out[v] = struct{}{}
	}
	return out
}
