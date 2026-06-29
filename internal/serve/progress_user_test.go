package serve_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenjarvis/lathe/internal/serve"
	"github.com/devenjarvis/lathe/internal/store"
)

// makeReadOnly makes dir reject new files (simulating a :ro mount) and restores
// it for cleanup. It skips under root, which bypasses directory permissions.
func makeReadOnly(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("cannot simulate a read-only directory as root")
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod read-only %s: %v", dir, err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func postProgress(t *testing.T, srv *serve.Server, path, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:4242")
	if user != "" {
		req.Header.Set(serve.DefaultUserHeader, user)
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func getPage(t *testing.T, srv *serve.Server, path, user string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if user != "" {
		req.Header.Set(serve.DefaultUserHeader, user)
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body=%s", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestProgressDedicatedDirPartitionsByUser(t *testing.T) {
	dir := t.TempDir()
	progDir := t.TempDir()
	makeTestTutorial(t, dir, "series", true) // parts part-01.md, part-02.md
	srv := serve.NewServer(dir, serve.WithProgressDir(progDir))

	if w := postProgress(t, srv, "/-/progress/series/part-01.md", "alice", `{"ratio":0.5}`); w.Code != http.StatusOK {
		t.Fatalf("alice save = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if w := postProgress(t, srv, "/-/progress/series/part-02.md", "bob", `{"ratio":0.9}`); w.Code != http.StatusOK {
		t.Fatalf("bob save = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// Progress lands on the dedicated volume, partitioned per user — and nothing
	// is written back into the (potentially read-only) tutorial directory.
	for _, u := range []string{"alice", "bob"} {
		if _, err := os.Stat(filepath.Join(progDir, u, "series.json")); err != nil {
			t.Errorf("expected progress file for %s: %v", u, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "series", "progress.json")); !os.IsNotExist(err) {
		t.Errorf("dedicated mode must not write progress into the tutorial dir (err=%v)", err)
	}

	// Each reader sees only their own saved position; an unauthenticated reader
	// (no header → default bucket) has none.
	if card := tutorialCard(t, getPage(t, srv, "/", "alice"), "series"); !strings.Contains(card, "Part 1 of 2 (50%)") {
		t.Errorf("alice card missing her progress; got:\n%s", card)
	}
	if card := tutorialCard(t, getPage(t, srv, "/", "bob"), "series"); !strings.Contains(card, "Part 2 of 2 (90%)") {
		t.Errorf("bob card missing his progress; got:\n%s", card)
	}
	if card := tutorialCard(t, getPage(t, srv, "/", ""), "series"); strings.Contains(card, "tutorial-progress") {
		t.Error("default user (no header) should have no saved progress")
	}
}

func TestReadOnlyTutorialsDirDisablesDelete(t *testing.T) {
	dir := t.TempDir()
	makeTestTutorial(t, dir, "victim", false)
	makeReadOnly(t, dir)

	srv := serve.NewServer(dir)

	req := httptest.NewRequest(http.MethodPost, "/-/delete/victim", nil)
	req.Header.Set("Origin", "http://localhost:4242")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete on read-only server = %d, want 405", w.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "victim")); err != nil {
		t.Errorf("tutorial must survive a rejected delete: %v", err)
	}
	if body := getPage(t, srv, "/", ""); strings.Contains(body, `class="delete-form"`) {
		t.Error("read-only list page must not render the delete button")
	}
}

func TestReadOnlyTutorialsWithProgressDirStillSaves(t *testing.T) {
	dir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	makeReadOnly(t, dir)
	progDir := t.TempDir()

	srv := serve.NewServer(dir, serve.WithProgressDir(progDir))

	w := postProgress(t, srv, "/-/progress/series/part-01.md", "alice", `{"ratio":0.5}`)
	if w.Code != http.StatusOK {
		t.Fatalf("save with read-only tutorials + writable progress = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(progDir, "alice", "series.json")); err != nil {
		t.Errorf("expected progress on the dedicated volume: %v", err)
	}

	// The reading page still offers saving (progress volume is writable) while the
	// list page keeps the delete button hidden (tutorials mount is read-only).
	if page := getPage(t, srv, "/series/part-01.md", "alice"); !strings.Contains(page, `id="saveProgressButton"`) {
		t.Error("expected the Save progress button when the progress volume is writable")
	}
	if body := getPage(t, srv, "/", "alice"); strings.Contains(body, `class="delete-form"`) {
		t.Error("delete button must stay hidden when the tutorials dir is read-only")
	}
}

func TestInPlaceReadOnlyDisablesProgressSaving(t *testing.T) {
	dir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	makeReadOnly(t, dir)

	srv := serve.NewServer(dir) // in-place: progress shares the read-only tutorials dir

	if page := getPage(t, srv, "/series/part-01.md", ""); strings.Contains(page, `id="saveProgressButton"`) {
		t.Error("Save progress button must be hidden when progress isn't writable")
	}

	// A stray direct POST no-ops cleanly rather than surfacing a 500.
	if w := postProgress(t, srv, "/-/progress/series/part-01.md", "", `{"ratio":0.5}`); w.Code != http.StatusOK {
		t.Fatalf("progress POST on read-only in-place = %d, want benign 200; body=%s", w.Code, w.Body.String())
	}
}

// TestProgressDisabledEvenOnWritableTutorials pins the fix for the chart's
// progress.enabled=false: with progress off, there's no save UI, no write, and
// no saved-position display — even though the tutorials dir is writable (which
// would otherwise enable in-place progress).
func TestProgressDisabledEvenOnWritableTutorials(t *testing.T) {
	dir := t.TempDir() // writable: in-place progress would normally be on here
	makeTestTutorial(t, dir, "series", true)
	// A pre-existing in-place progress that would otherwise display + be updatable.
	if err := store.WriteProgress(filepath.Join(dir, "series"), &store.Progress{Part: "part-01.md", Ratio: 0.5}); err != nil {
		t.Fatal(err)
	}

	srv := serve.NewServer(dir, serve.WithProgress(false))

	page := getPage(t, srv, "/series/part-01.md", "")
	if strings.Contains(page, `id="saveProgressButton"`) {
		t.Error("save button must be hidden when progress is disabled")
	}
	if strings.Contains(page, `data-saved-progress="0.5"`) {
		t.Error("disabled progress must not display a saved position")
	}

	// The endpoint no-ops (benign 200) and writes nothing.
	if w := postProgress(t, srv, "/-/progress/series/part-01.md", "", `{"ratio":0.9}`); w.Code != http.StatusOK {
		t.Fatalf("disabled progress POST = %d, want benign 200; body=%s", w.Code, w.Body.String())
	}
	prog, err := store.ReadProgress(filepath.Join(dir, "series"))
	if err != nil {
		t.Fatalf("read progress: %v", err)
	}
	if prog.Ratio != 0.5 {
		t.Errorf("disabled progress must not write; ratio=%v, want 0.5 (unchanged)", prog.Ratio)
	}

	// The list card shows no progress either.
	if card := tutorialCard(t, getPage(t, srv, "/", ""), "series"); strings.Contains(card, "tutorial-progress") {
		t.Error("disabled progress must not show on the list card")
	}
}

// TestProgressSameOriginAtRealHostname guards the CSRF check against regressing
// to a loopback-only allowlist: behind an ingress the page is served at a real
// hostname, so a same-origin save POST carries that Origin + Host and must be
// accepted (otherwise per-user progress is unreachable in its target deployment).
func TestProgressSameOriginAtRealHostname(t *testing.T) {
	dir := t.TempDir()
	progDir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	srv := serve.NewServer(dir, serve.WithProgressDir(progDir))

	req := httptest.NewRequest(http.MethodPost, "/-/progress/series/part-01.md", bytes.NewBufferString(`{"ratio":0.5}`))
	req.Host = "lathe.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://lathe.example.com")
	req.Header.Set(serve.DefaultUserHeader, "alice")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("same-origin save at real hostname = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(progDir, "alice", "series.json")); err != nil {
		t.Errorf("expected progress saved behind an ingress hostname: %v", err)
	}
}

// TestProgressForeignOriginRejected pins that the same-origin relaxation still
// rejects a genuinely cross-origin POST (CSRF defense intact).
func TestProgressForeignOriginRejected(t *testing.T) {
	dir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	srv := serve.NewServer(dir, serve.WithProgressDir(t.TempDir()))

	req := httptest.NewRequest(http.MethodPost, "/-/progress/series/part-01.md", bytes.NewBufferString(`{"ratio":0.5}`))
	req.Host = "lathe.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.com")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin save = %d, want 403", w.Code)
	}
}

// TestProgressDedicatedDirMonotonicGuardPerUser exercises the cross-part
// regression guard in dedicated mode (the guard's existing-progress read now
// goes through the per-user store, which the partition test never hits).
func TestProgressDedicatedDirMonotonicGuardPerUser(t *testing.T) {
	dir := t.TempDir()
	progDir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	srv := serve.NewServer(dir, serve.WithProgressDir(progDir))

	// alice saves a later position (manual write-through).
	if w := postProgress(t, srv, "/-/progress/series/part-02.md", "alice", `{"ratio":0.6}`); w.Code != http.StatusOK {
		t.Fatalf("alice initial save = %d; body=%s", w.Code, w.Body.String())
	}
	// An auto-save to an EARLIER part must not regress alice's saved position.
	w := postProgress(t, srv, "/-/progress/series/part-01.md", "alice", `{"ratio":0.9,"auto":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("alice auto-save = %d; body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Progress *store.Progress `json:"progress"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode auto-save response: %v", err)
	}
	if resp.Progress == nil || resp.Progress.Part != "part-02.md" {
		t.Errorf("auto-save should echo the non-regressed position (part-02.md), got %+v", resp.Progress)
	}
	saved, err := store.ReadProgressAt(filepath.Join(progDir, "alice", "series.json"))
	if err != nil {
		t.Fatalf("read alice progress: %v", err)
	}
	if saved.Part != "part-02.md" || saved.Ratio != 0.6 {
		t.Errorf("alice progress regressed on disk: %+v", saved)
	}

	// bob's guard is independent — he can save the earlier part freely.
	if w := postProgress(t, srv, "/-/progress/series/part-01.md", "bob", `{"ratio":0.3,"auto":true}`); w.Code != http.StatusOK {
		t.Fatalf("bob save = %d; body=%s", w.Code, w.Body.String())
	}
	if bob, err := store.ReadProgressAt(filepath.Join(progDir, "bob", "series.json")); err != nil || bob.Part != "part-01.md" {
		t.Errorf("bob progress wrong: %+v err=%v", bob, err)
	}
}

// TestProgressCustomUserHeader covers WithUserHeader / --user-header: a custom
// header partitions progress, and the default header is ignored when one is set.
func TestProgressCustomUserHeader(t *testing.T) {
	dir := t.TempDir()
	progDir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	srv := serve.NewServer(dir, serve.WithProgressDir(progDir), serve.WithUserHeader("X-My-User"))

	req := httptest.NewRequest(http.MethodPost, "/-/progress/series/part-01.md", bytes.NewBufferString(`{"ratio":0.5}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:4242")
	req.Header.Set("X-My-User", "alice")
	req.Header.Set(serve.DefaultUserHeader, "bob") // must be ignored
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("custom-header save = %d; body=%s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(progDir, "alice", "series.json")); err != nil {
		t.Errorf("expected progress under the custom header's user: %v", err)
	}
	if _, err := os.Stat(filepath.Join(progDir, "bob", "series.json")); !os.IsNotExist(err) {
		t.Errorf("default header must be ignored when a custom one is configured (err=%v)", err)
	}
}

// TestProgressEmptyUserHeaderSharesDefaultBucket covers WithUserHeader(""):
// per-user lookup is disabled and everyone collapses into the default bucket.
func TestProgressEmptyUserHeaderSharesDefaultBucket(t *testing.T) {
	dir := t.TempDir()
	progDir := t.TempDir()
	makeTestTutorial(t, dir, "series", true)
	srv := serve.NewServer(dir, serve.WithProgressDir(progDir), serve.WithUserHeader(""))

	for _, u := range []string{"alice", "bob"} {
		req := httptest.NewRequest(http.MethodPost, "/-/progress/series/part-01.md", bytes.NewBufferString(`{"ratio":0.5}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:4242")
		req.Header.Set(serve.DefaultUserHeader, u)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s save = %d; body=%s", u, w.Code, w.Body.String())
		}
	}

	entries, err := os.ReadDir(progDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "default" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("empty user-header should yield only the 'default' bucket, got %v", names)
	}
}
