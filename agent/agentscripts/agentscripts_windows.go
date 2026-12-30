package agentscripts

import (
	"context"
	"os"
	"os/exec"
	"syscall"

	"cdr.dev/slog/v3"
)

const errCommandSize syscall.Errno = 206

func cmdSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}

func cmdCancel(ctx context.Context, logger slog.Logger, cmd *exec.Cmd) func() error {
	return func() error {
		logger.Debug(ctx, "cmdCancel: sending interrupt to process", slog.F("pid", cmd.Process.Pid))
		return cmd.Process.Signal(os.Interrupt)
	}
}
