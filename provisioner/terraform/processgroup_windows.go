//go:build windows

package terraform

import (
	"os"
	"os/exec"
)

// killProcessGroup changes nothing on Windows, where the kill of the command
// ends Terraform alone and does not wait for the state file.
func killProcessGroup(*exec.Cmd, *stateFileKill) {}

// openStateFile opens the path for reading.
func openStateFile(path string) (*os.File, error) {
	return os.Open(path)
}
