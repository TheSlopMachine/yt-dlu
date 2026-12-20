//go:build windows

package ffmpeg

import (
	"io"
	"net"
	"os"
	"os/exec"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func configureProcessGroup(command *exec.Cmd) {
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		return command.Process.Kill()
	}
}

// prepareSecondStream bridges the second input stream over an ephemeral
// localhost socket on Windows without writing any temporary file to disk.
func prepareSecondStream(audio io.ReadCloser) (string, []*os.File, func(), chan error, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", "failed opening loopback socket for secondary stream", err)
	}
	done := make(chan error, 1)
	go copyStreamToListener(listener, audio, done)
	cleanup := func() {
		_ = listener.Close()
	}
	return "tcp://" + listener.Addr().String(), nil, cleanup, done, nil
}
