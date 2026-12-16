package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwing/isolated-dev/internal/clone"
	"github.com/mwing/isolated-dev/internal/runner"
)

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "t"},
	} {
		if _, err := runner.New(false).Run(context.Background(),
			runner.Command{Path: "git", Args: args, Dir: dir}); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitOnly commits one file and nothing else, so untracked files stay
// untracked.
func commitOnly(t *testing.T, dir, file, body, msg string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, file), body)
	for _, args := range [][]string{{"add", "--", file}, {"commit", "-qm", msg, "--", file}} {
		if _, err := runner.New(false).Run(context.Background(),
			runner.Command{Path: "git", Args: args, Dir: dir}); err != nil {
			t.Fatal(err)
		}
	}
}

func applyHarness(t *testing.T) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	h.env.Runner = runner.New(false)
	gitRepo(t, h.paths.ProjectDir)
	commitIn(t, h.paths.ProjectDir, "base.txt", "base\n", "base")
	return h, h.paths.ProjectDir
}

func TestCarriedInFilesAreNotTheClonesWork(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "notes.md"), "mine\n")
	writeFile(t, filepath.Join(project, "sub", "scratch.txt"), "mine too\n")
	clonePath := cloneAt(t, h, project)

	_ = applyClone(context.Background(), h.env, "clone-work")
	if got := h.stderr.String(); strings.Contains(got, "uncommitted") {
		t.Errorf("carried-in copies were reported as the clone's uncommitted work:\n%s", got)
	}

	writeFile(t, filepath.Join(clonePath, "agent-wip.txt"), "theirs\n")
	h.stderr.Reset()
	_ = applyClone(context.Background(), h.env, "clone-work")
	got := h.stderr.String()
	if !strings.Contains(got, "1 uncommitted change(s)") {
		t.Errorf("the clone's own change was not counted alone:\n%s", got)
	}
	if !strings.Contains(got, "2 more are unchanged copies") {
		t.Errorf("the carried-in copies were not set apart:\n%s", got)
	}
}

func TestApplyNamesUntrackedFilesTheMergeWouldOverwrite(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "dev.yaml"), "same\n")
	writeFile(t, filepath.Join(project, "edited.txt"), "mine\n")
	clonePath := cloneAt(t, h, project)
	writeFile(t, filepath.Join(clonePath, "edited.txt"), "theirs\n")
	commitIn(t, clonePath, "work.txt", "work\n", "work that also commits the copies")
	commitOnly(t, project, "host.txt", "host\n", "work on the host")

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v\n%s", err, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"identical  dev.yaml", "differs    edited.txt", "mv -- 'dev.yaml'",
		"git cat-file blob 'clone-work:edited.txt' | diff -- 'edited.txt' -", "Both histories have moved"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestABlockedFastForwardIsNotCalledDivergence(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "dev.yaml"), "same\n")
	clonePath := cloneAt(t, h, project)
	commitIn(t, clonePath, "work.txt", "work\n", "work that also commits the copy")

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v\n%s", err, h.stderr.String())
	}
	out := h.stdout.String()
	if strings.Contains(out, "Both histories have moved") {
		t.Errorf("a blocked fast-forward was reported as divergence:\n%s", out)
	}
	if !strings.Contains(out, "can fast-forward") || !strings.Contains(out, "identical  dev.yaml") {
		t.Errorf("the blocking file and the way forward are not named:\n%s", out)
	}
}

func TestApplyWarnsWhenTheClonesBaseIsOld(t *testing.T) {
	old := staleBehind
	staleBehind = 3
	t.Cleanup(func() { staleBehind = old })
	h, project := applyHarness(t)
	clonePath := cloneAt(t, h, project)
	commitIn(t, clonePath, "work.txt", "work\n", "work in the clone")
	for i := 0; i < staleBehind; i++ {
		commitIn(t, project, "host.txt", fmt.Sprintf("%d\n", i), fmt.Sprintf("host %d", i))
	}

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v\n%s", err, h.stderr.String())
	}
	out := h.stdout.String()
	if !strings.Contains(out, fmt.Sprintf("your branch has %d commit(s)", staleBehind)) ||
		!strings.Contains(out, "review its commits") {
		t.Errorf("an old base was not called out:\n%s", out)
	}
}

func TestCloneRmIsNotBlockedByCarriedInCopies(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "notes.md"), "mine\n")
	cloneAt(t, h, project)

	if err := h.run(t, "clone", "rm"); err != nil {
		t.Fatalf("a clone holding only copies of the user's files needed --force: %v", err)
	}

	clonePath := cloneAt(t, h, project)
	writeFile(t, filepath.Join(clonePath, "notes.md"), "changed by the agent\n")
	if err := h.run(t, "clone", "rm"); err == nil {
		t.Error("a clone holding a changed file was removed without --force")
	}
}

// A rename in the worktree column (a tracked file moved, the new name added
// with -N) carries its source as an extra field too.
func TestAWorktreeRenameIsCountedOnce(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "long.txt"), strings.Repeat("some longer content line\n", 5))
	commitOnly(t, project, "long.txt", strings.Repeat("some longer content line\n", 5), "long")
	clonePath := cloneAt(t, h, project)
	if err := os.Rename(filepath.Join(clonePath, "long.txt"), filepath.Join(clonePath, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.New(false).Run(context.Background(),
		runner.Command{Path: "git", Args: []string{"add", "-N", "moved.txt"}, Dir: clonePath}); err != nil {
		t.Fatal(err)
	}
	own, _, err := clone.Changes(context.Background(), runner.New(false), clonePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 || own[0] != "moved.txt" {
		t.Errorf("a worktree rename was not read as one change: %q", own)
	}
}

func TestALostExecutableBitIsNotIdentical(t *testing.T) {
	h, project := applyHarness(t)
	script := filepath.Join(project, "run.sh")
	writeFile(t, script, "#!/bin/sh\n")
	clonePath := cloneAt(t, h, project)
	if err := os.Chmod(filepath.Join(clonePath, "run.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	commitIn(t, clonePath, "work.txt", "work\n", "commits run.sh without its bit")
	commitOnly(t, project, "host.txt", "host\n", "work on the host")

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if out := h.stdout.String(); !strings.Contains(out, "differs    run.sh") {
		t.Errorf("a file that would lose its executable bit was called identical:\n%s", out)
	}
}

func TestAnUnreadableCloneIsNotRemovedWithoutForce(t *testing.T) {
	h, project := applyHarness(t)
	clonePath := cloneAt(t, h, project)
	if err := os.WriteFile(filepath.Join(clonePath, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := h.run(t, "clone", "rm")
	if err == nil || !strings.Contains(err.Error()+h.stderr.String()+h.stdout.String(), "could not be read") {
		t.Errorf("a clone whose working tree could not be read was not refused as unreadable: %v", err)
	}
}

func TestASymlinkTheBranchAddsIsNotIdentical(t *testing.T) {
	h, project := applyHarness(t)
	clonePath := cloneAt(t, h, project)
	if err := os.Symlink("target.txt", filepath.Join(clonePath, "link")); err != nil {
		t.Fatal(err)
	}
	commitIn(t, clonePath, "work.txt", "work\n", "adds a symlink")
	writeFile(t, filepath.Join(project, "link"), "target.txt")
	commitOnly(t, project, "host.txt", "host\n", "work on the host")

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if out := h.stdout.String(); !strings.Contains(out, "differs    link") {
		t.Errorf("a symlink the branch adds was called identical to a regular file:\n%s", out)
	}
}

func TestAFastForwardDoesNotOverwriteAnIgnoredFile(t *testing.T) {
	h, project := applyHarness(t)
	commitOnly(t, project, ".gitignore", ".env\n", "ignore .env")
	secret := filepath.Join(project, ".env")
	writeFile(t, secret, "SECRET\n")
	clonePath := cloneAt(t, h, project)
	writeFile(t, filepath.Join(clonePath, ".env"), "agent\n")
	run := runner.New(false)
	for _, args := range [][]string{{"add", "-f", ".env"}, {"commit", "-qm", "force in .env"}} {
		if _, err := run.Run(context.Background(), runner.Command{Path: "git", Args: args, Dir: clonePath}); err != nil {
			t.Fatal(err)
		}
	}

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "SECRET\n" {
		t.Fatalf("the ignored .env was overwritten with %q", b)
	}
	if out := h.stdout.String(); !strings.Contains(out, "differs    .env") {
		t.Errorf("the ignored collision was not named:\n%s", out)
	}
}

func TestTheAsideCommandKeepsDirectoriesApart(t *testing.T) {
	h, project := applyHarness(t)
	writeFile(t, filepath.Join(project, "a", "x"), "same\n")
	writeFile(t, filepath.Join(project, "b", "x"), "same\n")
	clonePath := cloneAt(t, h, project)
	commitIn(t, clonePath, "work.txt", "work\n", "commits both copies")

	if err := applyClone(context.Background(), h.env, "clone-work"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	out := h.stdout.String()
	if !strings.Contains(out, "/a' && mv -- 'a/x'") || !strings.Contains(out, "/b' && mv -- 'b/x'") {
		t.Errorf("both x files would land in one directory:\n%s", out)
	}
}
