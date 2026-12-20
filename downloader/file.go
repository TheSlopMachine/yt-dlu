package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/template"
)

const partStateSchemaVersion = 1

// PartState stores non-secret resume metadata alongside a .part file.
// Zero auth headers, cookies, or signed URLs are persisted.
type PartState struct {
	SchemaVersion  int    `json:"schema_version"`
	FormatID       string `json:"format_id"`
	TotalBytes     int64  `json:"total_bytes"`
	CompletedBytes int64  `json:"completed_bytes"`
	ETag           string `json:"etag,omitempty"`
	LastModified   string `json:"last_modified,omitempty"`
}

// FileResult summarizes a completed file download.
type FileResult struct {
	Path      string
	Bytes     int64
	Resumed   bool
	Restarted bool
	Metadata  StreamMetadata
	Duration  time.Duration
}

// DownloadToFile downloads request to destinationPath using .part + .part.state
// resume semantics and atomic rename on completion.
func DownloadToFile(ctx context.Context, downloader Downloader, request Request, destinationPath string) (FileResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader == nil {
		return FileResult{}, media.New(media.ErrInvalidInput, "downloader", request.Format.URL, "downloader is nil")
	}
	if destinationPath == "" {
		return FileResult{}, media.New(media.ErrInvalidInput, "downloader", request.Format.URL, "destination path is empty")
	}
	startedAt := time.Now()
	if err := os.MkdirAll(filepath.Dir(destinationPath), 0o755); err != nil {
		return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed to create destination directory", err)
	}

	partPath := destinationPath + ".part"
	statePath := destinationPath + ".part.state"

	var state PartState
	resumed := false
	restarted := false

	if loaded, ok := readPartState(statePath); ok && loaded.FormatID == request.Format.ID {
		if info, statErr := os.Stat(partPath); statErr == nil && info.Size() >= loaded.CompletedBytes {
			state = loaded
			if state.CompletedBytes > 0 {
				resumed = true
			}
		}
	}

	request.Mode = ModeFile
	request.StartByte = state.CompletedBytes
	stream, err := downloader.Open(ctx, request)
	if err != nil {
		return FileResult{}, err
	}
	metadata := stream.Metadata()

	// Validate origin identity on resume; restart cleanly if upstream mutated.
	if resumed && stateChanged(state, metadata) {
		_ = stream.Close()
		restarted = true
		resumed = false
		state = PartState{}
		_ = os.Remove(partPath)
		_ = os.Remove(statePath)

		request.StartByte = 0
		stream, err = downloader.Open(ctx, request)
		if err != nil {
			return FileResult{}, err
		}
		metadata = stream.Metadata()
	}
	defer func() { _ = stream.Close() }()

	expectedTotal := metadata.TotalBytes
	if resumed {
		if metadata.TotalBytes >= 0 {
			expectedTotal = state.CompletedBytes + metadata.TotalBytes
		} else {
			expectedTotal = state.TotalBytes
		}
	}
	if state.SchemaVersion == 0 {
		state = PartState{
			SchemaVersion: partStateSchemaVersion,
			FormatID:      request.Format.ID,
			TotalBytes:    expectedTotal,
			ETag:          metadata.ETag,
			LastModified:  metadata.LastModified,
		}
	}

	openFlags := os.O_CREATE | os.O_WRONLY
	if resumed {
		openFlags |= os.O_APPEND
	} else {
		openFlags |= os.O_TRUNC
	}
	file, err := os.OpenFile(partPath, openFlags, 0o644)
	if err != nil {
		return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed to open partial file", err)
	}

	written := state.CompletedBytes
	buffer := make([]byte, defaultReadFrameBytes)
	lastPersist := time.Now()
	persistState := func() {
		state.CompletedBytes = written
		state.TotalBytes = expectedTotal
		_ = writePartState(statePath, state)
		lastPersist = time.Now()
	}
	persistState()

	for {
		count, readErr := stream.Read(buffer)
		if count > 0 {
			wrote, writeErr := file.Write(buffer[:count])
			written += int64(wrote)
			if writeErr != nil {
				persistState()
				_ = file.Close()
				return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed writing partial file", writeErr)
			}
			if time.Since(lastPersist) >= 500*time.Millisecond {
				persistState()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			persistState()
			_ = file.Close()
			return FileResult{}, readErr
		}
	}

	if err := file.Sync(); err != nil {
		persistState()
		_ = file.Close()
		return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed syncing partial file", err)
	}
	if err := file.Close(); err != nil {
		persistState()
		return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed closing partial file", err)
	}

	if expectedTotal >= 0 && written != expectedTotal {
		persistState()
		return FileResult{}, media.New(media.ErrProtocol, "downloader", request.Format.URL, "downloaded byte count does not match expected total")
	}

	if err := template.CommitFile(partPath, destinationPath); err != nil {
		return FileResult{}, media.Wrap(media.ErrProtocol, "downloader", request.Format.URL, "failed committing completed download", err)
	}
	_ = os.Remove(statePath)

	return FileResult{
		Path:      destinationPath,
		Bytes:     written,
		Resumed:   resumed,
		Restarted: restarted,
		Metadata:  metadata,
		Duration:  time.Since(startedAt),
	}, nil
}

func stateChanged(state PartState, metadata StreamMetadata) bool {
	if state.ETag != "" && metadata.ETag != "" && state.ETag != metadata.ETag {
		return true
	}
	if state.LastModified != "" && metadata.LastModified != "" && state.LastModified != metadata.LastModified {
		return true
	}
	if state.TotalBytes > 0 && metadata.TotalBytes > 0 && state.TotalBytes != state.CompletedBytes+metadata.TotalBytes {
		return true
	}
	return false
}

func readPartState(statePath string) (PartState, bool) {
	data, err := os.ReadFile(statePath)
	if err != nil {
		return PartState{}, false
	}
	var state PartState
	if err := json.Unmarshal(data, &state); err != nil {
		return PartState{}, false
	}
	if state.SchemaVersion != partStateSchemaVersion {
		return PartState{}, false
	}
	return state, true
}

func writePartState(statePath string, state PartState) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return template.WriteFileAtomic(statePath, encoded, 0o600)
}
