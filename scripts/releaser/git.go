package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"golang.org/x/xerrors"
)

// gitOutput runs a read-only git command and returns trimmed stdout.
func gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", exitErr
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// gitRun runs a git command with stdout/stderr connected to the
// terminal.
func gitRun(args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}

// tagCommit returns the commit that tag points to.
func tagCommit(tag string) (string, error) {
	return gitOutput("rev-list", "-n", "1", tag)
}

// aheadBehind returns how many commits head has that base lacks, and
// how many base has that head lacks.
func aheadBehind(base, head string) (ahead, behind int, err error) {
	out, err := gitOutput("rev-list", "--left-right", "--count", base+"..."+head)
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(out, "%d %d", &behind, &ahead); err != nil {
		return 0, 0, xerrors.Errorf("parse rev-list count %q: %w", out, err)
	}
	return ahead, behind, nil
}
