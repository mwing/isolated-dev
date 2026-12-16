package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mwing/isolated-dev/internal/clone"
)

// untrackedCollisions are untracked files in the project that the branch
// adds: git refuses to merge or fast-forward over them, and does not say
// whether moving them loses anything.
func untrackedCollisions(ctx context.Context, env *Env, project, branch string) (identical, differ []string) {
	base, err := projectGit(ctx, env, project, "merge-base", "HEAD", branch)
	if err != nil {
		return nil, nil
	}
	added, err := projectGit(ctx, env, project, "diff", "--name-only", "-z", "--no-renames",
		"--diff-filter=A", strings.TrimSpace(base), branch)
	if err != nil {
		return nil, nil
	}
	// Ignored files count too: git treats them as expendable and a
	// fast-forward would replace the user's .env with one the agent forced in.
	tracked, err := projectGit(ctx, env, project, "ls-files", "-z")
	if err != nil {
		return nil, nil
	}
	inIndex := map[string]bool{}
	for _, p := range strings.Split(tracked, "\x00") {
		if p != "" {
			inIndex[p] = true
		}
	}
	for _, p := range strings.Split(added, "\x00") {
		if p == "" || inIndex[p] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(project, p)); err != nil {
			continue
		}
		if sameAsBlob(ctx, env, project, branch, p) {
			identical = append(identical, p)
			continue
		}
		differ = append(differ, p)
	}
	return identical, differ
}

// sameAsBlob reports whether the project's untracked file holds exactly the
// branch's version, executable bit included: moving aside a file whose mode
// the branch would not restore loses that mode.
//
// cat-file, not show: the raw blob, with no textconv or filter run on content
// the agent chose. Sizes are compared first, so a large blob is never read
// into memory to be found different.
func sameAsBlob(ctx context.Context, env *Env, project, branch, path string) bool {
	f, info, err := clone.OpenRegular(filepath.Join(project, path))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	size, err := projectGit(ctx, env, project, "cat-file", "-s", branch+":"+path)
	if err != nil || strings.TrimSpace(size) != strconv.FormatInt(info.Size(), 10) {
		return false
	}
	tree, err := projectGit(ctx, env, project, "ls-tree", branch, "--", path)
	if err != nil {
		return false
	}
	want := "100644"
	if info.Mode().Perm()&0o111 != 0 {
		want = "100755"
	}
	// Exactly the regular-file mode the local file has: a symlink (120000)
	// whose target text matches the file's bytes is not the same file.
	if !strings.HasPrefix(tree, want+" ") {
		return false
	}
	blob, err := projectGit(ctx, env, project, "cat-file", "blob", branch+":"+path)
	if err != nil {
		return false
	}
	local, err := io.ReadAll(f)
	return err == nil && blob == string(local)
}

func clonedBase(ctx context.Context, env *Env, project, branch string) (short, date string, behind int, ok bool) {
	base, err := projectGit(ctx, env, project, "merge-base", "HEAD", branch)
	if err != nil {
		return "", "", 0, false
	}
	base = strings.TrimSpace(base)
	info, err := projectGit(ctx, env, project, "log", "-1", "--format=%h %cs", base)
	if err != nil {
		return "", "", 0, false
	}
	count, err := projectGit(ctx, env, project, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return "", "", 0, false
	}
	fields := strings.Fields(info)
	n, _ := strconv.Atoi(strings.TrimSpace(count))
	if len(fields) != 2 {
		return "", "", 0, false
	}
	return fields[0], fields[1], n, true
}
