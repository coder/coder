package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const symlinkMode = "120000"

type entry struct {
	mode string
	oid  string
	size int64
}

type file struct {
	mode string
	text string
}

type tree struct {
	dir     string
	ref     string
	entries map[string]entry
	root    *os.Root
	extras  []string
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Review the stored objects, even when a repository has replace refs.
	cmd.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
	return cmd.Output()
}

func gitTree(dir, ref string) (*tree, error) {
	out, err := git(dir, "ls-tree", "-rlz", ref)
	if err != nil {
		return nil, fmt.Errorf("Git tree unavailable")
	}
	t := &tree{dir: dir, ref: ref, entries: make(map[string]entry)}
	for record := range strings.SplitSeq(string(out), "\x00") {
		meta, name, ok := strings.Cut(record, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		size, _ := strconv.ParseInt(fields[3], 10, 64)
		t.entries[name] = entry{mode: fields[0], oid: fields[2], size: size}
	}
	return t, nil
}

func localTrees(dir string) (*tree, *tree, error) {
	out, err := git(dir, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, nil, fmt.Errorf("Git index unavailable")
	}
	index := &tree{dir: dir, entries: make(map[string]entry)}
	working := &tree{dir: dir, entries: make(map[string]entry)}
	for record := range strings.SplitSeq(string(out), "\x00") {
		meta, name, ok := strings.Cut(record, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if fields[2] == "0" {
			index.entries[name] = entry{mode: fields[0], oid: fields[1], size: -1}
		}
		working.entries[name] = entry{}
	}
	out, err = git(dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, nil, fmt.Errorf("untracked paths unavailable")
	}
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name != "" {
			working.entries[name] = entry{}
			working.extras = append(working.extras, name)
		}
	}
	working.root, err = os.OpenRoot(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("working tree unavailable")
	}
	return index, working, nil
}

func changedPaths(dir, base string, t *tree) ([]string, error) {
	// Treat renames as removal plus addition so classification covers both names.
	args := []string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--name-only", "-z"}
	if t.ref != "" {
		args = append(args, base, t.ref)
	} else if t.root == nil {
		args = append(args, "--cached", base)
	} else {
		args = append(args, base)
	}
	out, err := git(dir, append(args, "--")...)
	if err != nil {
		return nil, fmt.Errorf("Git changes unavailable")
	}
	return append(strings.Split(string(out), "\x00"), t.extras...), nil
}

func (t *tree) read(name string) (file, error) {
	if t.root != nil {
		return t.readWorking(name)
	}
	e, ok := t.entries[name]
	if !ok {
		return file{}, nil
	}
	f := file{mode: e.mode}
	if f.mode != "100644" && f.mode != "100755" && f.mode != symlinkMode {
		return f, fmt.Errorf("unsupported Git file mode %s", f.mode)
	}
	size := e.size
	if size < 0 {
		out, err := git(t.dir, "cat-file", "-s", e.oid)
		if err != nil {
			return f, fmt.Errorf("Git blob size unavailable")
		}
		size, err = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			return f, fmt.Errorf("invalid Git blob size")
		}
	}
	if size > maxFileSize {
		return f, fmt.Errorf("file exceeds %d bytes", maxFileSize)
	}
	out, err := git(t.dir, "cat-file", "blob", e.oid)
	if err != nil {
		return f, fmt.Errorf("Git blob unavailable")
	}
	f.text = string(out)
	return f, nil
}

func (t *tree) readWorking(name string) (file, error) {
	name = filepath.FromSlash(name)
	info, err := t.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return file{}, nil
	}
	if err != nil {
		return file{}, fmt.Errorf("working file unavailable")
	}
	var f file
	if info.Mode()&os.ModeSymlink != 0 {
		f.mode = symlinkMode
		f.text, err = t.root.Readlink(name)
		if err != nil {
			return f, fmt.Errorf("link target unavailable")
		}
		return f, nil
	}
	if !info.Mode().IsRegular() {
		return f, fmt.Errorf("unsupported working file mode")
	}
	f.mode = "100644"
	if info.Mode()&0o100 != 0 {
		f.mode = "100755"
	}
	if info.Size() > maxFileSize {
		return f, fmt.Errorf("file exceeds %d bytes", maxFileSize)
	}
	handle, err := t.root.Open(name)
	if err != nil {
		return f, fmt.Errorf("working file unavailable")
	}
	defer handle.Close()
	out, err := io.ReadAll(io.LimitReader(handle, maxFileSize+1))
	if err != nil {
		return f, fmt.Errorf("working file unreadable")
	}
	if len(out) > maxFileSize {
		return f, fmt.Errorf("file exceeds %d bytes", maxFileSize)
	}
	f.text = string(out)
	return f, nil
}
