package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/devenjarvis/lathe/internal/store"
	"github.com/spf13/cobra"
)

var (
	copyTutorial  string
	copyAll       bool
	copyCommit    bool
	copyPush      bool
	copyOverwrite bool
	copyMessage   string
)

var copyCmd = &cobra.Command{
	Use:   "copy <destination-repo>",
	Short: "Copy stored tutorial(s) into a git repo, optionally committing & pushing",
	Long: `Copy one or more stored tutorials from ~/.lathe/tutorials into a destination
repository's tutorials/ directory.

With no --tutorial/--all flag you're prompted to pick one (or all). With --commit
the copy is git add-ed and committed in the destination repo; --push also pushes
(and implies --commit). An existing tutorial is left alone unless you confirm the
overwrite (or pass --overwrite).`,
	Args: cobra.ExactArgs(1),
	RunE: runCopy,
}

func runCopy(cmd *cobra.Command, args []string) error {
	dest := args[0]
	out := cmd.OutOrStdout()

	if info, err := os.Stat(dest); err != nil || !info.IsDir() {
		return fmt.Errorf("destination is not a directory: %s", dest)
	}

	// Push without a commit is meaningless, so --push implies --commit. Derive
	// locals rather than mutating the flag vars (which persist across runs).
	commit := copyCommit || copyPush
	push := copyPush

	if commit && !gitOK(dest, "rev-parse", "--is-inside-work-tree") {
		return fmt.Errorf("destination is not a git repository: %s (needed for --commit/--push)", dest)
	}
	if copyAll && copyTutorial != "" {
		return fmt.Errorf("use either --tutorial or --all, not both")
	}

	slugs, err := store.ListSlugs()
	if err != nil {
		return err
	}
	if len(slugs) == 0 {
		_, _ = fmt.Fprintln(out, "No tutorials stored yet. Run /lathe in your coding agent to generate one.")
		return nil
	}

	in := bufio.NewReader(cmd.InOrStdin())

	var selected []string
	switch {
	case copyAll:
		selected = slugs
	case copyTutorial != "":
		if !contains(slugs, copyTutorial) {
			return fmt.Errorf("tutorial %q not found (see `lathe list`)", copyTutorial)
		}
		selected = []string{copyTutorial}
	default:
		selected, err = promptSelectTutorials(out, in, slugs)
		if err != nil {
			return err
		}
	}

	destTutorials := filepath.Join(dest, "tutorials")
	if err := os.MkdirAll(destTutorials, 0755); err != nil {
		return fmt.Errorf("create %s: %w", destTutorials, err)
	}

	var copied []string
	for _, slug := range selected {
		target := filepath.Join(destTutorials, slug)
		if _, err := os.Stat(target); err == nil && !copyOverwrite {
			if !promptOverwrite(out, in, slug) {
				_, _ = fmt.Fprintf(out, "Skipped %s (already exists)\n", slug)
				continue
			}
		}
		if err := store.CopyOut(slug, destTutorials); err != nil {
			return err
		}
		copied = append(copied, slug)
		_, _ = fmt.Fprintf(out, "Copied %s -> %s\n", slug, target)
	}

	if len(copied) == 0 {
		_, _ = fmt.Fprintln(out, "Nothing copied.")
		return nil
	}
	if !commit {
		return nil
	}
	return commitAndPush(cmd, dest, copied, push)
}

// commitAndPush stages, commits, and optionally pushes exactly the copied
// tutorial paths. The staging, the empty-change check, AND the commit are all
// scoped to `-- tutorials/<slug>`, so work already staged in the destination
// repo is never swept into the auto-generated commit (a blanket `git commit`
// would commit the whole index). A no-op copy (identical content) stages nothing
// in those paths, so it skips the commit instead of failing on an empty one;
// --push still runs, so a previously-committed-but-unpushed copy reaches the
// remote.
func commitAndPush(cmd *cobra.Command, dest string, copied []string, push bool) error {
	out := cmd.OutOrStdout()
	paths := make([]string, 0, len(copied))
	for _, slug := range copied {
		paths = append(paths, filepath.Join("tutorials", slug))
	}

	// A gitignored tutorials/ path makes `git add` fail after the files are
	// already on disk; catch it up front with an actionable message.
	for _, p := range paths {
		if gitOK(dest, "check-ignore", "-q", "--", p) {
			return fmt.Errorf("destination repo ignores %q (per .gitignore); the tutorial was copied to disk but can't be committed — remove the ignore rule, then commit it manually", p)
		}
	}

	if err := runGit(cmd, dest, append([]string{"add", "--"}, paths...)...); err != nil {
		return fmt.Errorf("git add (the tutorial was copied to disk but not committed): %w", err)
	}
	// `git diff --cached --quiet -- <paths>` exits 0 when nothing in those paths
	// is staged — scoped so unrelated staged changes don't mask a true no-op.
	if gitOK(dest, append([]string{"diff", "--cached", "--quiet", "--"}, paths...)...) {
		_, _ = fmt.Fprintln(out, "No changes to commit.")
	} else {
		msg := copyMessage
		if msg == "" {
			msg = defaultCommitMessage(copied)
		}
		// Commit only the copied paths; any unrelated staged changes stay in the
		// index, uncommitted.
		if err := runGit(cmd, dest, append([]string{"commit", "-m", msg, "--"}, paths...)...); err != nil {
			return fmt.Errorf("git commit: %w", err)
		}
		_, _ = fmt.Fprintf(out, "Committed: %s\n", msg)
	}

	if push {
		if err := runGit(cmd, dest, "push"); err != nil {
			return fmt.Errorf("git push: %w", err)
		}
		_, _ = fmt.Fprintln(out, "Pushed.")
	}
	return nil
}

func defaultCommitMessage(copied []string) string {
	if len(copied) == 1 {
		return "Add tutorial: " + copied[0]
	}
	return fmt.Sprintf("Add %d tutorials: %s", len(copied), strings.Join(copied, ", "))
}

// promptSelectTutorials lists the slugs and reads one selection: a number, a
// slug name, or "a"/"all". EOF (e.g. a non-interactive run with no input)
// surfaces a clear error pointing at the flags.
func promptSelectTutorials(out io.Writer, in *bufio.Reader, slugs []string) ([]string, error) {
	_, _ = fmt.Fprintln(out, "Available tutorials:")
	for i, s := range slugs {
		_, _ = fmt.Fprintf(out, "  %d) %s\n", i+1, s)
	}
	_, _ = fmt.Fprintln(out, "  a) all tutorials")
	_, _ = fmt.Fprintf(out, "Select a tutorial to copy [1-%d, slug, or 'a' for all]: ", len(slugs))

	line, err := in.ReadString('\n')
	choice := strings.TrimSpace(line)
	if choice == "" {
		if err != nil {
			return nil, fmt.Errorf("no tutorial selected (use --tutorial or --all for non-interactive runs)")
		}
		return nil, fmt.Errorf("no tutorial selected")
	}
	switch strings.ToLower(choice) {
	case "a", "all":
		return slugs, nil
	}
	if n, convErr := strconv.Atoi(choice); convErr == nil {
		if n < 1 || n > len(slugs) {
			return nil, fmt.Errorf("selection out of range: %d", n)
		}
		return []string{slugs[n-1]}, nil
	}
	if contains(slugs, choice) {
		return []string{choice}, nil
	}
	return nil, fmt.Errorf("unknown tutorial: %q", choice)
}

func promptOverwrite(out io.Writer, in *bufio.Reader, slug string) bool {
	_, _ = fmt.Fprintf(out, "Tutorial %q already exists at the destination. Overwrite? [y/N]: ", slug)
	line, _ := in.ReadString('\n')
	return strings.ToLower(strings.TrimSpace(line)) == "y"
}

// runGit runs git in dir, streaming its output so the user sees commit/push
// progress and errors.
func runGit(cmd *cobra.Command, dir string, args ...string) error {
	g := exec.Command("git", args...)
	g.Dir = dir
	g.Stdout = cmd.OutOrStdout()
	g.Stderr = cmd.ErrOrStderr()
	return g.Run()
}

// gitOK runs git in dir quietly and reports whether it exited 0.
func gitOK(dir string, args ...string) bool {
	g := exec.Command("git", args...)
	g.Dir = dir
	return g.Run() == nil
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func init() {
	copyCmd.Flags().StringVar(&copyTutorial, "tutorial", "", "slug of the tutorial to copy (prompts if omitted)")
	copyCmd.Flags().BoolVar(&copyAll, "all", false, "copy all stored tutorials")
	copyCmd.Flags().BoolVar(&copyCommit, "commit", false, "git add + commit the copied tutorial(s) in the destination repo")
	copyCmd.Flags().BoolVar(&copyPush, "push", false, "git push after committing (implies --commit)")
	copyCmd.Flags().BoolVar(&copyOverwrite, "overwrite", false, "overwrite existing tutorials without prompting")
	copyCmd.Flags().StringVarP(&copyMessage, "message", "m", "", "commit message (default: a generated summary)")
	rootCmd.AddCommand(copyCmd)
}
