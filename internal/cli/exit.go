package cli

import (
	"context"
	"errors"
	"io"
	"syscall"

	"github.com/TheSlopMachine/lifecycle"
	"github.com/TheSlopMachine/yt-dlu/media"
)

// Deterministic exit codes matching docs/design/09-cli-and-ux.md.
const (
	ExitSuccess      = 0
	ExitGeneral      = 1
	ExitUsage        = 2
	ExitNotFound     = 3
	ExitAccessDenied = 4
	ExitNetwork      = 5
	ExitExternalTool = 6
	ExitCanceled     = 7
	ExitConflict     = 8
)

var batchExitPriority = []int{
	ExitCanceled,
	ExitExternalTool,
	ExitAccessDenied,
	ExitUsage,
	ExitConflict,
	ExitNetwork,
	ExitNotFound,
	ExitGeneral,
}

// ExitCodeFor maps an error to the deterministic yt-dlu CLI exit code.
func ExitCodeFor(err error) int {
	if err == nil {
		return ExitSuccess
	}
	var exit *lifecycle.ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	if IsBrokenPipeError(err) {
		return ExitSuccess
	}
	switch {
	case errors.Is(err, media.ErrCanceled), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ExitCanceled
	case errors.Is(err, media.ErrExternalTool):
		return ExitExternalTool
	case errors.Is(err, media.ErrAuthRequired), errors.Is(err, media.ErrGeoBlocked), errors.Is(err, media.ErrDRMProtected):
		return ExitAccessDenied
	case errors.Is(err, media.ErrInvalidInput):
		return ExitUsage
	case errors.Is(err, media.ErrConflict):
		return ExitConflict
	case errors.Is(err, media.ErrRateLimited), errors.Is(err, media.ErrProtocol):
		return ExitNetwork
	case errors.Is(err, media.ErrUnsupported), errors.Is(err, media.ErrNotFound):
		return ExitNotFound
	case errors.Is(err, media.ErrExhausted):
		return ExitGeneral
	default:
		return ExitGeneral
	}
}

// IsBrokenPipeError reports whether err was caused by a downstream pipe reader
// closing early (for example mpv or head stopping before EOF).
func IsBrokenPipeError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) || isPlatformBrokenPipeError(err)
}

// MergeBatchExitCode selects the highest-priority non-zero exit code for a
// batch invocation without --fail-fast.
func MergeBatchExitCode(current, candidate int) int {
	if current == ExitSuccess {
		return candidate
	}
	if candidate == ExitSuccess {
		return current
	}
	if current == candidate {
		return current
	}
	for _, code := range batchExitPriority {
		if current == code || candidate == code {
			return code
		}
	}
	return ExitGeneral
}

func silentExitError(code int) error {
	return &lifecycle.ExitError{Code: code}
}
