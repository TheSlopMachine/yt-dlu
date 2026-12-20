//go:build windows

package cli

import (
	"errors"
	"syscall"
)

// errorNoData is Windows ERROR_NO_DATA (232), "The pipe is being closed".
const errorNoData syscall.Errno = 232

func isPlatformBrokenPipeError(err error) bool {
	return errors.Is(err, syscall.ERROR_BROKEN_PIPE) || errors.Is(err, errorNoData)
}
