package strutil

import (
	"maps"
	"slices"
	"testing"
)

func TestFirstNonEmptyTrimmed(t *testing.T) {
	if got := FirstNonEmptyTrimmed("", "   ", "\t\n", "  alpha  ", "beta"); got != "alpha" {
		t.Fatalf("FirstNonEmptyTrimmed = %q, want %q", got, "alpha")
	}
	if got := FirstNonEmptyTrimmed("", " "); got != "" {
		t.Fatalf("FirstNonEmptyTrimmed all blank = %q, want empty", got)
	}
	if got := FirstNonEmptyTrimmed(); got != "" {
		t.Fatalf("FirstNonEmptyTrimmed empty = %q, want empty", got)
	}
}

func TestNormalizeSlice(t *testing.T) {
	got := NormalizeSlice([]string{"  Person ", "", "car", "PERSON", "  Car", "dog"}, true)
	want := []string{"person", "car", "dog"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeSlice(lower=true) = %v, want %v", got, want)
	}

	gotCase := NormalizeSlice([]string{"  ID-1 ", "ID-2", "ID-1", "id-1", " "}, false)
	wantCase := []string{"ID-1", "ID-2", "id-1"}
	if !slices.Equal(gotCase, wantCase) {
		t.Fatalf("NormalizeSlice(lower=false) = %v, want %v", gotCase, wantCase)
	}

	empty := NormalizeSlice(nil, false)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("NormalizeSlice(nil) = %#v, want non-nil empty slice", empty)
	}
}

func TestNormalizeSet(t *testing.T) {
	got := NormalizeSet([]string{" Admin@Example.Invalid ", "", "admin@example.invalid", "Ops@Example.Invalid"}, true)
	want := map[string]struct{}{
		"admin@example.invalid": {},
		"ops@example.invalid":   {},
	}
	if !maps.Equal(got, want) {
		t.Fatalf("NormalizeSet(lower=true) = %v, want %v", got, want)
	}

	gotCase := NormalizeSet([]string{" A ", "a", " "}, false)
	wantCase := map[string]struct{}{
		"A": {},
		"a": {},
	}
	if !maps.Equal(gotCase, wantCase) {
		t.Fatalf("NormalizeSet(lower=false) = %v, want %v", gotCase, wantCase)
	}
}
