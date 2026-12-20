package archive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/TheSlopMachine/yt-dlu/media"
)

func TestFileStoreRecordReloadAndCrashLine(test *testing.T) {
	path := filepath.Join(test.TempDir(), "archive.txt")
	store, err := Open(path)
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}

	ctx := context.Background()
	entry := Entry{Extractor: "youtube", MediaID: "dQw4w9WgXcQ"}
	if found, err := store.Contains(ctx, entry.Key()); err != nil || found {
		test.Fatalf("expected empty archive miss, got found=%v err=%v", found, err)
	}
	if err := store.Record(ctx, entry); err != nil {
		test.Fatalf("Record failed: %v", err)
	}
	// Duplicate record must be a safe no-op.
	if err := store.Record(ctx, entry); err != nil {
		test.Fatalf("duplicate Record failed: %v", err)
	}
	if err := store.Close(); err != nil {
		test.Fatalf("Close failed: %v", err)
	}

	// Simulate an incomplete trailing line written before a hard crash.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		test.Fatalf("open append failed: %v", err)
	}
	_, _ = file.WriteString("corrupt partial")
	_ = file.Close()

	reloaded, err := Open(path)
	if err != nil {
		test.Fatalf("reload Open failed: %v", err)
	}
	defer func() { _ = reloaded.Close() }()

	if found, err := reloaded.Contains(ctx, entry.Key()); err != nil || !found {
		test.Fatalf("expected persisted entry hit, got found=%v err=%v", found, err)
	}
	if found, _ := reloaded.Contains(ctx, "corrupt partial"); found {
		test.Fatalf("incomplete crash line must be ignored")
	}

	if err := reloaded.Record(ctx, Entry{Extractor: "bad key", MediaID: "1"}); !errors.Is(err, media.ErrInvalidInput) {
		test.Fatalf("expected ErrInvalidInput for whitespace in key, got %v", err)
	}
}

func TestFileStoreConcurrentRecord(test *testing.T) {
	path := filepath.Join(test.TempDir(), "concurrent.txt")
	store, err := Open(path)
	if err != nil {
		test.Fatalf("Open failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	var waitGroup sync.WaitGroup
	for index := 0; index < 20; index++ {
		waitGroup.Add(1)
		go func(number int) {
			defer waitGroup.Done()
			if err := store.Record(context.Background(), Entry{
				Extractor: "site",
				MediaID:   fmt.Sprintf("item-%d", number),
			}); err != nil {
				test.Errorf("Record %d failed: %v", number, err)
			}
		}(index)
	}
	waitGroup.Wait()

	for index := 0; index < 20; index++ {
		found, err := store.Contains(context.Background(), fmt.Sprintf("site item-%d", index))
		if err != nil || !found {
			test.Fatalf("missing concurrently recorded item-%d: found=%v err=%v", index, found, err)
		}
	}
}
