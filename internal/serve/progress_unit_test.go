package serve

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeUser(t *testing.T) {
	cases := map[string]string{
		"alice":                 "alice",
		"Bob.Smith@example.com": "Bob.Smith@example.com",
		"user_name-1":           "user_name-1",
		"":                      defaultUser,
		"   ":                   defaultUser,
		".":                     defaultUser,
		"..":                    defaultUser,
		"...":                   defaultUser,
		"a b":                   "ab",
	}
	for in, want := range cases {
		if got := sanitizeUser(in); got != want {
			t.Errorf("sanitizeUser(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeUserNeverTraverses(t *testing.T) {
	for _, in := range []string{"../../etc/passwd", "a/../../b", `..\..\win`, "/abs/path", "x/y/z"} {
		got := sanitizeUser(in)
		if strings.ContainsAny(got, `/\`) {
			t.Errorf("sanitizeUser(%q) = %q, contains a path separator", in, got)
		}
		if got == "" || got == "." || got == ".." {
			t.Errorf("sanitizeUser(%q) = %q, want a safe non-dot segment", in, got)
		}
	}
}

func TestSanitizeUserTruncates(t *testing.T) {
	if got := sanitizeUser(strings.Repeat("a", 200)); len(got) != maxUserLen {
		t.Errorf("sanitizeUser(long) length = %d, want %d", len(got), maxUserLen)
	}
}

func TestProgressFileInPlace(t *testing.T) {
	s := &Server{} // progressDir == "" → legacy in-place layout, user ignored
	got, ok := s.progressFile("/tut/dir", "slug", "alice")
	if !ok {
		t.Fatal("in-place progressFile should be ok")
	}
	if want := filepath.Join("/tut/dir", "progress.json"); got != want {
		t.Errorf("progressFile in-place = %q, want %q", got, want)
	}
}

func TestProgressFileDedicatedPerUser(t *testing.T) {
	s := &Server{progressDir: "/data/progress"}
	got, ok := s.progressFile("/tut/dir", "my-slug", "alice")
	if !ok {
		t.Fatal("dedicated progressFile should be ok")
	}
	if want := filepath.Join("/data/progress", "alice", "my-slug.json"); got != want {
		t.Errorf("progressFile dedicated = %q, want %q", got, want)
	}
}

func TestProgressFileRejectsSlugTraversal(t *testing.T) {
	s := &Server{progressDir: "/data/progress"}
	if _, ok := s.progressFile("/tut/dir", "../evil", "alice"); ok {
		t.Error("progressFile should reject a slug that escapes the per-user directory")
	}
}

func TestDirWritable(t *testing.T) {
	if dirWritable("") {
		t.Error(`dirWritable("") = true, want false`)
	}
	if dirWritable(filepath.Join(t.TempDir(), "does-not-exist")) {
		t.Error("dirWritable(missing) = true, want false")
	}
	if !dirWritable(t.TempDir()) {
		t.Error("dirWritable(tempdir) = false, want true")
	}
}
