package clone

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mwing/isolated-dev/internal/runner"
)

// Changes sorts a clone's uncommitted changes into its own and the untracked
// files it was handed when it was made, which are byte-identical copies of
// files still in the project. Only the first kind is work a deletion would
// lose.
//
// The project is the one recorded beside the clone, never one the clone
// names. Without it every change is the clone's own, and a status that cannot
// be read is an error the caller must treat as work at risk.
func Changes(ctx context.Context, run runner.Runner, path string) (own []string, carried int, err error) {
	out, err := cloneGitOutput(ctx, run, path, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, 0, err
	}
	origin := projectOf(path)
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		code, rel := entry[:2], entry[3:]
		// A rename or copy, in either the index or the worktree column,
		// carries its source as the next NUL field.
		if strings.ContainsAny(code, "RC") {
			i++
		}
		if code == "??" && origin != "" && sameFile(filepath.Join(path, rel), filepath.Join(origin, rel)) {
			carried++
			continue
		}
		own = append(own, rel)
	}
	return own, carried, nil
}

// sameFile compares two regular files byte for byte without ever reading more
// than they share or blocking on what the clone's side turns out to be: the
// clone is the agent's, so its file may be a FIFO, a link, or a terabyte of
// sparse zeroes swapped in after git listed it.
func sameFile(clonePath, projectPath string) bool {
	pi, err := os.Lstat(projectPath)
	if err != nil || !pi.Mode().IsRegular() {
		return false
	}
	a, ai, err := OpenRegular(clonePath)
	if err != nil {
		return false
	}
	defer func() { _ = a.Close() }()
	if ai.Size() != pi.Size() {
		return false
	}
	b, bi, err := OpenRegular(projectPath)
	if err != nil {
		return false
	}
	defer func() { _ = b.Close() }()
	if bi.Size() != ai.Size() {
		return false
	}
	return sameContent(a, b)
}

// OpenRegular opens a file only if it is a regular file, deciding on the open
// handle so nothing can be swapped in between the check and the read: the file
// itself is never followed as a link, and a FIFO does not block.
func OpenRegular(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, os.ErrInvalid
	}
	return f, info, nil
}

func sameContent(a, b io.Reader) bool {
	x := make([]byte, 64<<10)
	y := make([]byte, 64<<10)
	for {
		n, aerr := io.ReadFull(a, x)
		m, berr := io.ReadFull(b, y)
		if n != m || !bytes.Equal(x[:n], y[:m]) {
			return false
		}
		aEnd := aerr == io.EOF || aerr == io.ErrUnexpectedEOF
		bEnd := berr == io.EOF || berr == io.ErrUnexpectedEOF
		if aEnd || bEnd {
			return aEnd && bEnd
		}
		if aerr != nil || berr != nil {
			return false
		}
	}
}
