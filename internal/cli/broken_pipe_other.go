//go:build !windows

package cli

func isPlatformBrokenPipeError(_ error) bool {
	return false
}
