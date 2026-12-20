//go:build windows

package ffmpeg

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"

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
func prepareSecondStream(ctx context.Context, audio io.ReadCloser) (string, []*os.File, func(), chan error, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, nil, media.Wrap(media.ErrExternalTool, "ffmpeg", "", "failed opening loopback socket for secondary stream", err)
	}

	var mutex sync.Mutex
	var activeConn net.Conn
	closed := false

	done := make(chan error, 1)
	go func() {
		defer func() {
			_ = listener.Close()
		}()
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			done <- acceptErr
			return
		}
		mutex.Lock()
		if closed {
			mutex.Unlock()
			_ = conn.Close()
			done <- ctx.Err()
			return
		}
		activeConn = conn
		mutex.Unlock()

		defer func() {
			mutex.Lock()
			activeConn = nil
			mutex.Unlock()
			_ = conn.Close()
		}()
		done <- copyStreamWithCancel(ctx, conn, audio)
	}()

	cleanup := func() {
		mutex.Lock()
		closed = true
		conn := activeConn
		activeConn = nil
		mutex.Unlock()
		_ = listener.Close()
		if conn != nil {
			_ = conn.Close()
		}
	}
	return "tcp://" + listener.Addr().String(), nil, cleanup, done, nil
}
