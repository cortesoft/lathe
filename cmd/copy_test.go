package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devenjarvis/lathe/internal/store"
)

func resetCopyFlags(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		copyTutorial = ""
		copyAll = false
		copyCommit = false
		copyPush = false
		copyOverwrite = false
		copyMessage = ""
		copyCmd.SetIn(nil)
		copyCmd.SetOut(nil)
		copyCmd.SetErr(nil)
	})
}

// runCopyCmd invokes the copy command's RunE with the given stdin, capturing
// stdout+stderr. Flags are set on the package vars by the caller (mirroring the
// other cmd tests), so call resetCopyFlags first.
func runCopyCmd(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	copyCmd.SetIn(strings.NewReader(stdin))
	copyCmd.SetOut(&out)
	copyCmd.SetErr(&out)
	err := copyCmd.RunE(copyCmd, args)
	return out.String(), err
}

func TestCopyByFlagNoGit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth-zig", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()

	resetCopyFlags(t)
	copyTutorial = "synth-zig"
	out, err := runCopyCmd(t, "", dest)
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	for _, f := range []string{"metadata.json", "part-01.md"} {
		if _, err := os.Stat(filepath.Join(dest, "tutorials", "synth-zig", f)); err != nil {
			t.Errorf("%s not copied: %v", f, err)
		}
	}
}

func TestCopyExcludesProgressSidecar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	tutDir := writeTutorial(t, home, "synth-zig", store.StatusVerified, []string{"part-01.md"})
	if err := os.WriteFile(filepath.Join(tutDir, "progress.json"), []byte(`{"ratio":0.5}`), 0644); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()

	resetCopyFlags(t)
	copyTutorial = "synth-zig"
	if out, err := runCopyCmd(t, "", dest); err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dest, "tutorials", "synth-zig", "progress.json")); !os.IsNotExist(err) {
		t.Errorf("progress.json should not be copied (err=%v)", err)
	}
}

func TestCopyPromptSelectByNumber(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "aaa", store.StatusVerified, []string{"part-01.md"})
	writeTutorial(t, home, "bbb", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()

	resetCopyFlags(t)
	out, err := runCopyCmd(t, "1\n", dest) // sorted: aaa=1, bbb=2
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dest, "tutorials", "aaa", "metadata.json")); err != nil {
		t.Errorf("aaa not copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "tutorials", "bbb")); !os.IsNotExist(err) {
		t.Error("bbb should not be copied")
	}
}

func TestCopyPromptSelectAll(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "aaa", store.StatusVerified, []string{"part-01.md"})
	writeTutorial(t, home, "bbb", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()

	resetCopyFlags(t)
	out, err := runCopyCmd(t, "all\n", dest)
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	for _, slug := range []string{"aaa", "bbb"} {
		if _, err := os.Stat(filepath.Join(dest, "tutorials", slug, "metadata.json")); err != nil {
			t.Errorf("%s not copied: %v", slug, err)
		}
	}
}

func TestCopyAllFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "aaa", store.StatusVerified, []string{"part-01.md"})
	writeTutorial(t, home, "bbb", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()

	resetCopyFlags(t)
	copyAll = true
	out, err := runCopyCmd(t, "", dest)
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	for _, slug := range []string{"aaa", "bbb"} {
		if _, err := os.Stat(filepath.Join(dest, "tutorials", slug, "metadata.json")); err != nil {
			t.Errorf("%s not copied: %v", slug, err)
		}
	}
}

func TestCopyOverwriteDeclinedKeepsExisting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	existing := filepath.Join(dest, "tutorials", "synth")
	if err := os.MkdirAll(existing, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "marker.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}

	resetCopyFlags(t)
	copyTutorial = "synth"
	out, err := runCopyCmd(t, "n\n", dest)
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Skipped") {
		t.Errorf("expected a skip message, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(existing, "marker.txt")); err != nil {
		t.Errorf("declined overwrite must leave the existing copy intact: %v", err)
	}
}

func TestCopyOverwriteAcceptedReplaces(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	existing := filepath.Join(dest, "tutorials", "synth")
	if err := os.MkdirAll(existing, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "marker.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}

	resetCopyFlags(t)
	copyTutorial = "synth"
	if out, err := runCopyCmd(t, "y\n", dest); err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(existing, "marker.txt")); !os.IsNotExist(err) {
		t.Errorf("accepted overwrite should clean-replace the dir (marker survived: %v)", err)
	}
	if _, err := os.Stat(filepath.Join(existing, "metadata.json")); err != nil {
		t.Errorf("new content missing after overwrite: %v", err)
	}
}

func TestCopyOverwriteFlagSkipsPrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	existing := filepath.Join(dest, "tutorials", "synth")
	if err := os.MkdirAll(existing, 0755); err != nil {
		t.Fatal(err)
	}

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyOverwrite = true
	out, err := runCopyCmd(t, "", dest) // no stdin: must not block on a prompt
	if err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(existing, "metadata.json")); err != nil {
		t.Errorf("--overwrite should have replaced without prompting: %v", err)
	}
}

func TestCopyDestNotDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})

	resetCopyFlags(t)
	copyTutorial = "synth"
	if _, err := runCopyCmd(t, "", filepath.Join(home, "does-not-exist")); err == nil {
		t.Error("expected an error for a missing destination")
	}
}

func TestCopyUnknownTutorial(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()

	resetCopyFlags(t)
	copyTutorial = "nope"
	if _, err := runCopyCmd(t, "", dest); err == nil {
		t.Error("expected an error for an unknown tutorial")
	}
}

// --- git-backed tests ---

func gitTestEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	// Hermetic git: ignore the host's global/system config for both these test
	// invocations and the subprocess `lathe copy` spawns.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initRepo(t *testing.T, dir string) string {
	t.Helper()
	gitT(t, dir, "-c", "init.defaultBranch=main", "init")
	gitT(t, dir, "config", "user.email", "test@example.com")
	gitT(t, dir, "config", "user.name", "Test")
	gitT(t, dir, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# repo\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", "README.md")
	gitT(t, dir, "commit", "-m", "init")
	return gitT(t, dir, "branch", "--show-current")
}

func TestCopyCommit(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	initRepo(t, dest)

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	out, err := runCopyCmd(t, "", dest)
	if err != nil {
		t.Fatalf("copy --commit: %v\n%s", err, out)
	}
	if subj := gitT(t, dest, "log", "-1", "--format=%s"); subj != "Add tutorial: synth" {
		t.Errorf("commit subject = %q, want %q", subj, "Add tutorial: synth")
	}
	if files := gitT(t, dest, "ls-files", "tutorials/synth"); !strings.Contains(files, "metadata.json") {
		t.Errorf("tutorial not tracked: %q", files)
	}
	// The scoped `git add` must not have swept the untracked README change etc.
	if status := gitT(t, dest, "status", "--porcelain"); status != "" {
		t.Errorf("working tree should be clean after commit, got:\n%s", status)
	}
}

func TestCopyCommitCustomMessage(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	initRepo(t, dest)

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	copyMessage = "share synth tutorial"
	if out, err := runCopyCmd(t, "", dest); err != nil {
		t.Fatalf("copy: %v\n%s", err, out)
	}
	if subj := gitT(t, dest, "log", "-1", "--format=%s"); subj != "share synth tutorial" {
		t.Errorf("commit subject = %q", subj)
	}
}

func TestCopyCommitRequiresGitRepo(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir() // a plain dir, not a git repo

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	if _, err := runCopyCmd(t, "", dest); err == nil {
		t.Error("expected an error: --commit on a non-git destination")
	}
}

func TestCopyCommitLeavesUnrelatedStagedChanges(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	initRepo(t, dest)
	// Pre-stage an unrelated change in the destination repo.
	if err := os.WriteFile(filepath.Join(dest, "unrelated.txt"), []byte("wip"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dest, "add", "unrelated.txt")

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	if out, err := runCopyCmd(t, "", dest); err != nil {
		t.Fatalf("copy --commit: %v\n%s", err, out)
	}

	// The commit must contain only the tutorial, not the unrelated staged file.
	committed := gitT(t, dest, "show", "--name-only", "--format=", "HEAD")
	if strings.Contains(committed, "unrelated.txt") {
		t.Errorf("commit swept in an unrelated staged file:\n%s", committed)
	}
	if !strings.Contains(committed, "tutorials/synth/metadata.json") {
		t.Errorf("commit missing the tutorial:\n%s", committed)
	}
	// ...and that unrelated change is still staged, uncommitted.
	if staged := gitT(t, dest, "diff", "--cached", "--name-only"); !strings.Contains(staged, "unrelated.txt") {
		t.Errorf("unrelated.txt should remain staged, got:\n%q", staged)
	}
}

func TestCopyCommitGitignoredTutorialsErrorsButFilesCopied(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})
	dest := t.TempDir()
	initRepo(t, dest)
	if err := os.WriteFile(filepath.Join(dest, ".gitignore"), []byte("tutorials/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dest, "add", ".gitignore")
	gitT(t, dest, "commit", "-m", "ignore tutorials")

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	out, err := runCopyCmd(t, "", dest)
	if err == nil {
		t.Fatalf("expected an error when tutorials/ is gitignored\n%s", out)
	}
	if !strings.Contains(err.Error(), "ignores") {
		t.Errorf("error should name the ignore: %v", err)
	}
	// The files were still copied to disk (the failure is at commit time only).
	if _, statErr := os.Stat(filepath.Join(dest, "tutorials", "synth", "metadata.json")); statErr != nil {
		t.Errorf("tutorial should be on disk despite the commit failure: %v", statErr)
	}
}

func TestCopyPushFlushesPriorUnpushedCommit(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})

	bareParent := t.TempDir()
	gitT(t, bareParent, "init", "--bare", "remote.git")
	bare := filepath.Join(bareParent, "remote.git")

	dest := t.TempDir()
	branch := initRepo(t, dest)
	gitT(t, dest, "remote", "add", "origin", bare)
	gitT(t, dest, "push", "-u", "origin", branch)

	// Commit the tutorial locally without pushing.
	resetCopyFlags(t)
	copyTutorial = "synth"
	copyCommit = true
	if out, err := runCopyCmd(t, "", dest); err != nil {
		t.Fatalf("copy --commit: %v\n%s", err, out)
	}
	if subj := gitT(t, bare, "log", "-1", "--format=%s", branch); subj == "Add tutorial: synth" {
		t.Fatal("precondition failed: the remote already has the tutorial")
	}

	// Re-copy identical content with --push: no new commit, but the prior one is flushed.
	copyCommit = false
	copyPush = true
	copyOverwrite = true // re-copy the already-present tutorial without prompting
	out, err := runCopyCmd(t, "", dest)
	if err != nil {
		t.Fatalf("copy --push: %v\n%s", err, out)
	}
	if !strings.Contains(out, "No changes to commit.") || !strings.Contains(out, "Pushed.") {
		t.Errorf("expected a no-op commit then a push, got:\n%s", out)
	}
	if subj := gitT(t, bare, "log", "-1", "--format=%s", branch); subj != "Add tutorial: synth" {
		t.Errorf("remote %s head = %q, want the flushed commit", branch, subj)
	}
}

func TestCopyPushImpliesCommitAndReachesRemote(t *testing.T) {
	gitTestEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeTutorial(t, home, "synth", store.StatusVerified, []string{"part-01.md"})

	bareParent := t.TempDir()
	gitT(t, bareParent, "init", "--bare", "remote.git")
	bare := filepath.Join(bareParent, "remote.git")

	dest := t.TempDir()
	branch := initRepo(t, dest)
	gitT(t, dest, "remote", "add", "origin", bare)
	gitT(t, dest, "push", "-u", "origin", branch) // establish upstream

	resetCopyFlags(t)
	copyTutorial = "synth"
	copyPush = true // implies --commit
	out, err := runCopyCmd(t, "", dest)
	if err != nil {
		t.Fatalf("copy --push: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Pushed.") {
		t.Errorf("expected a push confirmation, got:\n%s", out)
	}
	if subj := gitT(t, bare, "log", "-1", "--format=%s", branch); subj != "Add tutorial: synth" {
		t.Errorf("remote %s head = %q, want the copied commit", branch, subj)
	}
}
