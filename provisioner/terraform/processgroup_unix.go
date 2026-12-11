//go:build !windows

package terraform

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// killProcessGroup starts the command in a process group of its own, and
// makes the kill of the command a kill of that group: of Terraform and of
// what Terraform started. With a state file, the group is killed when that
// file is whole, see stateFileKill.stop.
func killProcessGroup(cmd *exec.Cmd, state *stateFileKill) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		group := -cmd.Process.Pid
		if state != nil {
			state.stop(func(sig syscall.Signal) error {
				return syscall.Kill(group, sig)
			})
		}
		return syscall.Kill(group, syscall.SIGKILL)
	}
}

// stop stops the process group with the state file whole, for the kill
// that follows. It stops the group and looks at the file. While the file is
// not whole, it lets the group run on for stateFileKillInterval and stops
// it again. After the timeout it leaves the group stopped whatever the file
// holds. It returns early when the group is gone.
// signal sends a signal to the group.
func (k *stateFileKill) stop(signal func(syscall.Signal) error) {
	k.entered.Store(true)
	deadline := time.Now().Add(k.timeout)
	for {
		if err := signal(syscall.SIGSTOP); err != nil {
			return
		}
		time.Sleep(stateFileKillSettle)
		if foundationStateFileWhole(k.path, k.limit) {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		if err := signal(syscall.SIGCONT); err != nil {
			return
		}
		time.Sleep(stateFileKillInterval)
	}
}

// openStateFile opens the path for reading. It does not follow a link as
// the last name of the path and does not wait for a writer of a FIFO.
func openStateFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	// The open of a link fails with one of these.
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
		return nil, errStateFileNotRegular
	}
	return file, err
}
