package clone

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// git lists a regular file and the agent swaps a FIFO in before it is read: a
// plain open for reading would block the host until something wrote to it.
func TestComparingAFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project.txt")
	if err := os.WriteFile(project, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "clone.txt")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}

	done := make(chan bool, 1)
	go func() { done <- sameFile(fifo, project) }()
	select {
	case same := <-done:
		if same {
			t.Error("a FIFO was called identical to a regular file")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("comparing a FIFO blocked")
	}
}

func TestALinkIsNeverTheSameFile(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project.txt")
	if err := os.WriteFile(project, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "clone.txt")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	if sameFile(link, project) {
		t.Error("a symlink to the project's file was called the same file")
	}
}
