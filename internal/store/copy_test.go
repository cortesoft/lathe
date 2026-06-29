package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devenjarvis/lathe/internal/store"
)

func writeStored(t *testing.T, home, slug string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(home, ".lathe", "tutorials", slug)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestListSlugs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeStored(t, home, "bbb", map[string]string{"metadata.json": `{"slug":"bbb"}`})
	writeStored(t, home, "aaa", map[string]string{"metadata.json": `{"slug":"aaa"}`})
	// A dir without metadata and a stray file are both skipped.
	if err := os.MkdirAll(filepath.Join(home, ".lathe", "tutorials", "nometa"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".lathe", "tutorials", "stray.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	slugs, err := store.ListSlugs()
	if err != nil {
		t.Fatal(err)
	}
	if len(slugs) != 2 || slugs[0] != "aaa" || slugs[1] != "bbb" {
		t.Errorf("ListSlugs() = %v, want [aaa bbb]", slugs)
	}
}

func TestCopyOutCopiesContentNotProgress(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeStored(t, home, "synth", map[string]string{
		"metadata.json": `{"slug":"synth"}`,
		"part-01.md":    "# one",
		"progress.json": `{"ratio":0.5}`,
	})
	destTut := filepath.Join(t.TempDir(), "tutorials")

	if err := store.CopyOut("synth", destTut); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(destTut, "synth", "part-01.md")); err != nil || string(b) != "# one" {
		t.Errorf("part not copied: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(destTut, "synth", "metadata.json")); err != nil {
		t.Errorf("metadata not copied: %v", err)
	}
	// Reader-progress state must not be published into the destination.
	if _, err := os.Stat(filepath.Join(destTut, "synth", "progress.json")); !os.IsNotExist(err) {
		t.Errorf("progress.json should be excluded (err=%v)", err)
	}
}

func TestCopyOutCleanReplace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeStored(t, home, "synth", map[string]string{
		"metadata.json": `{"slug":"synth"}`,
		"part-01.md":    "# one",
	})
	destTut := filepath.Join(t.TempDir(), "tutorials")
	// A pre-existing copy with a stale file that no longer exists in the source.
	if err := os.MkdirAll(filepath.Join(destTut, "synth"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destTut, "synth", "stale.md"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := store.CopyOut("synth", destTut); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(destTut, "synth", "stale.md")); !os.IsNotExist(err) {
		t.Errorf("clean replace should remove stale files (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(destTut, "synth", "part-01.md")); err != nil {
		t.Errorf("new content missing: %v", err)
	}
}

func TestCopyOutRejectsBadSlugAndMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	destTut := filepath.Join(t.TempDir(), "tutorials")
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`} {
		if err := store.CopyOut(bad, destTut); err == nil {
			t.Errorf("CopyOut(%q) = nil, want error", bad)
		}
	}
	if err := store.CopyOut("missing", destTut); err == nil {
		t.Error("CopyOut(missing) = nil, want not-found error")
	}
}
