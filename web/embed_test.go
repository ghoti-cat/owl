package web

import (
	"strings"
	"testing"
)

func TestEmbedDefaults(t *testing.T) {
	fsys, err := DistFS()
	if err != nil {
		t.Fatalf("DistFS: %v", err)
	}
	if fsys == nil {
		t.Fatal("DistFS returned nil")
	}
	// HasBuiltUI should not panic regardless of whether frontend build artifacts exist.
	_ = HasBuiltUI()
	if !strings.Contains(FallbackHTML, "/api/v1/healthz") {
		t.Fatal("FallbackHTML missing healthz link")
	}
}
