package template

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteFileAtomic writes content to a sibling temporary file, syncs it to
// disk, and atomically renames it to destinationPath.
func WriteFileAtomic(destinationPath string, content []byte, permission os.FileMode) error {
	directory := filepath.Dir(destinationPath)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".yt-dlu-tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(temporaryPath)
		}
	}()

	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := temporary.Chmod(permission); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set temporary file permissions: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := CommitFile(temporaryPath, destinationPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// CommitFile ensures destinationPath's parent directory exists and renames
// temporaryPath into place.
func CommitFile(temporaryPath, destinationPath string) error {
	if err := os.MkdirAll(filepath.Dir(destinationPath), 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	if err := os.Rename(temporaryPath, destinationPath); err != nil {
		return fmt.Errorf("commit file rename: %w", err)
	}
	return nil
}
