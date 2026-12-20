// Package archive records completed media identifiers in an append-only
// UTF-8 keyed text store with zero CGo dependencies and O(1) runtime lookups.
package archive

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
)

// Entry describes one completed media record.
type Entry struct {
	Extractor  string
	MediaID    string
	RecordedAt time.Time
}

// Key returns the canonical lookup key "<extractor> <media-id>".
func (entry Entry) Key() string {
	return entry.Extractor + " " + entry.MediaID
}

// Store records completed media identifiers across runs.
type Store interface {
	Contains(ctx context.Context, key string) (bool, error)
	Record(ctx context.Context, entry Entry) error
	Close() error
}

// FileStore is a concurrency-safe append-only UTF-8 text archive store.
// Line format: "<extractor> <media-id> <iso8601-utc-timestamp>\n".
type FileStore struct {
	path     string
	lockPath string
	mutex    sync.Mutex
	seen     map[string]struct{}
	closed   bool
}

// Open opens or initializes an append-only archive at filePath.
// An incomplete trailing line left by a hard crash is safely ignored.
func Open(filePath string) (*FileStore, error) {
	if filePath == "" {
		return nil, media.New(media.ErrInvalidInput, "archive", "", "archive path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return nil, media.Wrap(media.ErrProtocol, "archive", "", "failed creating archive directory", err)
	}
	store := &FileStore{
		path:     filePath,
		lockPath: filePath + ".lock",
		seen:     make(map[string]struct{}),
	}
	if err := store.loadExisting(); err != nil {
		return nil, err
	}
	return store, nil
}

func (store *FileStore) loadExisting() error {
	file, err := os.Open(store.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return media.Wrap(media.ErrProtocol, "archive", "", "failed opening archive file", err)
	}
	defer func() { _ = file.Close() }()

	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadString('\n')
		// Ignore a truncated trailing line without a newline left by a crash.
		if readErr != nil && line == "" {
			break
		}
		if readErr != nil && !strings.HasSuffix(line, "\n") {
			break
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if readErr != nil {
				break
			}
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 2 {
			store.seen[fields[0]+" "+fields[1]] = struct{}{}
		}
		if readErr != nil {
			break
		}
	}
	return nil
}

// Contains reports whether key is already recorded.
func (store *FileStore) Contains(_ context.Context, key string) (bool, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	if store.closed {
		return false, media.New(media.ErrConflict, "archive", "", "archive store is closed")
	}
	_, found := store.seen[strings.TrimSpace(key)]
	return found, nil
}

// Record appends entry if not already present, guarded by an advisory lock file.
func (store *FileStore) Record(ctx context.Context, entry Entry) error {
	if entry.Extractor == "" || entry.MediaID == "" {
		return media.New(media.ErrInvalidInput, "archive", "", "archive entry requires Extractor and MediaID")
	}
	if strings.ContainsAny(entry.Extractor, " \t\r\n") || strings.ContainsAny(entry.MediaID, " \t\r\n") {
		return media.New(media.ErrInvalidInput, "archive", "", "archive entry fields must not contain whitespace")
	}
	key := entry.Key()

	store.mutex.Lock()
	defer store.mutex.Unlock()
	if store.closed {
		return media.New(media.ErrConflict, "archive", "", "archive store is closed")
	}
	if _, already := store.seen[key]; already {
		return nil
	}

	release, err := acquireAdvisoryLock(ctx, store.lockPath)
	if err != nil {
		return err
	}
	defer release()

	timestamp := entry.RecordedAt
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	} else {
		timestamp = timestamp.UTC()
	}
	line := fmt.Sprintf("%s %s %s\n", entry.Extractor, entry.MediaID, timestamp.Format(time.RFC3339))

	file, err := os.OpenFile(store.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return media.Wrap(media.ErrProtocol, "archive", "", "failed opening archive file for append", err)
	}
	if _, err := file.WriteString(line); err != nil {
		_ = file.Close()
		return media.Wrap(media.ErrProtocol, "archive", "", "failed appending archive entry", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return media.Wrap(media.ErrProtocol, "archive", "", "failed syncing archive file", err)
	}
	if err := file.Close(); err != nil {
		return media.Wrap(media.ErrProtocol, "archive", "", "failed closing archive file", err)
	}

	store.seen[key] = struct{}{}
	return nil
}

// Close marks the store closed.
func (store *FileStore) Close() error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	store.closed = true
	return nil
}

func acquireAdvisoryLock(ctx context.Context, lockPath string) (func(), error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = lockFile.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, media.Wrap(media.ErrProtocol, "archive", "", "failed acquiring archive lock", err)
		}
		if time.Now().After(deadline) {
			return nil, media.New(media.ErrConflict, "archive", "", "timed out waiting for archive lock")
		}
		select {
		case <-ctx.Done():
			return nil, media.Wrap(media.ErrCanceled, "archive", "", "archive lock wait canceled", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
