package fsutil

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPathWithinRoot(t *testing.T) {
	tests := []struct {
		root   string
		target string
		want   bool
	}{
		{"/var/lib/owl", "/var/lib/owl", true},
		{"/var/lib/owl", "/var/lib/owl/cam1/seg.mp4", true},
		{"/var/lib/owl", "/var/lib/owl2/cam1/seg.mp4", false},
		{"/var/lib/owl", "/var/lib/owl/../etc/passwd", false},
		{"/", "/var/lib/owl", true},
		{"", "/var/lib/owl", false},
		{"/var/lib/owl", "", false},
	}
	for _, tc := range tests {
		if got := PathWithinRoot(tc.root, tc.target); got != tc.want {
			t.Errorf("PathWithinRoot(%q, %q) = %v, want %v", tc.root, tc.target, got, tc.want)
		}
	}
}

func TestResolveContainedPathAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	insideFile := filepath.Join(root, "cam1", "clip.mp4")
	if err := os.MkdirAll(filepath.Dir(insideFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(insideFile, []byte("ok"), 0o640); err != nil {
		t.Fatal(err)
	}

	resolved, err := ResolveContainedPath(root, insideFile)
	if err != nil {
		t.Fatalf("ResolveContainedPath(inside) failed: %v", err)
	}
	if resolved == "" {
		t.Fatal("expected non-empty resolved path")
	}

	// Root itself is rejected (must be strictly inside root).
	if _, err := ResolveContainedPath(root, root); err == nil {
		t.Fatal("expected error for root == target")
	}

	// Lexical escape rejected.
	if _, err := ResolveContainedPath(root, filepath.Join(root, "..", "escape.mp4")); err == nil {
		t.Fatal("expected error for lexical traversal")
	}

	// Symlink pointing outside root must be rejected.
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "cam1", "link.mp4")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveContainedPath(root, linkPath); err == nil {
		t.Fatal("expected error for symlink escaping root")
	}

	// ResolveContainedPathAny succeeds when second root matches.
	gotAny, err := ResolveContainedPathAny([]string{"", outside, root}, insideFile)
	if err != nil || gotAny != resolved {
		t.Fatalf("ResolveContainedPathAny = (%q, %v), want (%q, nil)", gotAny, err, resolved)
	}
	if _, err := ResolveContainedPathAny([]string{"", " "}, insideFile); err == nil {
		t.Fatal("expected error when no roots configured")
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "snapshot.jpg")

	payload := []byte("first-version")
	if err := WriteFileAtomic(dst, payload, 0o640); err != nil {
		t.Fatalf("WriteFileAtomic first write failed: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("perm = %o, want 0640", info.Mode().Perm())
	}

	// Overwrite atomically and verify no leftover temp files.
	payload2 := []byte("second-version-longer")
	if err := WriteFileAtomic(dst, payload2, 0o600); err != nil {
		t.Fatalf("WriteFileAtomic overwrite failed: %v", err)
	}
	got2, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got2, payload2) {
		t.Fatalf("got %q, want %q", got2, payload2)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "snapshot.jpg" {
		t.Fatalf("unexpected directory entries after atomic write: %v", entries)
	}
}
