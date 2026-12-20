//go:build !windows

package ffmpeg

import (
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func configureProcessGroup(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
}

// prepareSecondStream passes the second stream directly via ExtraFiles (pipe:3)
// so zero temporary files or network ports are created on Unix.
func prepareSecondStream(ctx context.Context, audio io.ReadCloser) (string, []*os.File, func(), chan error, error) {
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		return "", nil, nil, nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", "failed creating secondary pipe", err)
	}
	done := make(chan error, 1)
	go func() {
		defer func() { _ = writePipe.Close() }()
		done <- copyStreamWithCancel(ctx, writePipe, audio)
	}()
	cleanup := func() {
		_ = writePipe.Close()
		_ = readPipe.Close()
	}
	return "pipe:3", []*os.File{readPipe}, cleanup, done, nil
}
