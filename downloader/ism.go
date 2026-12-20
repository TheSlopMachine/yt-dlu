package downloader

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TheSlopMachine/yt-dlu/extract/manifest"
	"github.com/TheSlopMachine/yt-dlu/media"
	"github.com/TheSlopMachine/yt-dlu/transport"
)

const defaultISMMaxBodyBytes = 16 << 20 // 16 MiB

// ISMDownloader downloads Microsoft Smooth Streaming (ISM) manifests in pure Go
// and synthesizes a minimal fragmented MP4 (PIFF) initialization header.
type ISMDownloader struct {
	client transport.Doer
}

// NewISMDownloader constructs an ISM downloader backed by client.
func NewISMDownloader(client transport.Doer) *ISMDownloader {
	return &ISMDownloader{client: client}
}

// Name returns the downloader identifier.
func (downloader *ISMDownloader) Name() string { return "ism" }

// Protocols returns supported canonical protocols.
func (downloader *ISMDownloader) Protocols() []media.Protocol {
	return []media.Protocol{media.ProtocolISM}
}

// Capabilities describes ISMDownloader's runtime guarantees.
func (downloader *ISMDownloader) Capabilities() media.Capabilities {
	return media.Capabilities{
		SupportsPipe:   true,
		SupportsResume: true,
		SupportsLive:   true,
		Idempotent:     true,
	}
}

// Open fetches and parses the ISM manifest and streams the PIFF init header followed by segments.
func (downloader *ISMDownloader) Open(ctx context.Context, request Request) (StreamReader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if downloader.client == nil {
		return nil, media.New(media.ErrInvalidInput, "ism", request.Format.URL, "ISM downloader requires a non-nil transport.Doer")
	}
	if request.Format.DRMProtected {
		return nil, media.New(media.ErrDRMProtected, "ism", request.Format.URL, "format is DRM-protected and cannot be downloaded")
	}
	if request.Format.URL == "" {
		return nil, media.New(media.ErrInvalidInput, "ism", "", "ISM manifest URL is empty")
	}
	request = request.normalized()

	body, err := fetchSmallBytes(ctx, downloader.client, request.Format.URL, request.Format.Headers, defaultISMMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	parsed, err := manifest.ParseISM(body, request.Format.URL)
	if err != nil {
		return nil, err
	}
	if parsed.HasDRM {
		return nil, media.New(media.ErrDRMProtected, "ism", request.Format.URL, "ISM manifest contains DRM protection header")
	}

	streamIndex, level, ok := selectISMStreamAndLevel(parsed, request.Format.Bitrate)
	if !ok {
		return nil, media.New(media.ErrNotFound, "ism", request.Format.URL, "ISM manifest has no playable stream")
	}
	segments, err := streamIndex.ExpandSegments(parsed.BaseURL, level)
	if err != nil {
		return nil, err
	}
	if len(segments) == 0 {
		return nil, media.New(media.ErrNotFound, "ism", request.Format.URL, "ISM stream has no segments")
	}

	initHeader := buildMinimalPIFFHeader(parsed.TimeScale, streamIndex.Type, level)

	streamCtx, cancel := context.WithCancel(ctx)
	pipeReader, pipeWriter := io.Pipe()
	reader := &ismStreamReader{
		pipeReader: pipeReader,
		pipeWriter: pipeWriter,
		cancel:     cancel,
		request:    request,
		startedAt:  time.Now(),
		totalSegs:  len(segments),
		metadata: StreamMetadata{
			Protocol:   media.ProtocolISM,
			Container:  media.ContainerMP4,
			TotalBytes: -1,
			IsLive:     parsed.IsLive,
		},
	}

	go reader.run(streamCtx, downloader.client, initHeader, segments)
	return reader, nil
}

func selectISMStreamAndLevel(parsed *manifest.ISMManifest, targetBitrate int64) (manifest.ISMStreamIndex, manifest.ISMQualityLevel, bool) {
	var selectedStream manifest.ISMStreamIndex
	found := false
	for _, stream := range parsed.Streams {
		if len(stream.QualityLevels) == 0 {
			continue
		}
		if stream.Type == "video" {
			selectedStream = stream
			found = true
			break
		}
		if !found {
			selectedStream = stream
			found = true
		}
	}
	if !found {
		return manifest.ISMStreamIndex{}, manifest.ISMQualityLevel{}, false
	}

	best := selectedStream.QualityLevels[0]
	for _, candidate := range selectedStream.QualityLevels[1:] {
		if targetBitrate > 0 && candidate.Bitrate == targetBitrate {
			return selectedStream, candidate, true
		}
		if candidate.Bitrate > best.Bitrate {
			best = candidate
		}
	}
	return selectedStream, best, true
}

type ismStreamReader struct {
	pipeReader   *io.PipeReader
	pipeWriter   *io.PipeWriter
	cancel       context.CancelFunc
	request      Request
	metadata     StreamMetadata
	startedAt    time.Time
	totalSegs    int
	segmentsDone atomic.Int64
	downloaded   atomic.Int64
	closeOnce    sync.Once
}

func (reader *ismStreamReader) Metadata() StreamMetadata { return reader.metadata }
func (reader *ismStreamReader) CanSeek() bool            { return false }

func (reader *ismStreamReader) Seek(_ int64, _ int) (int64, error) {
	return 0, media.New(media.ErrUnsupported, "ism", reader.request.Format.URL, "ISM stream does not support seeking")
}

func (reader *ismStreamReader) Progress() media.Progress {
	progress := buildProgress(reader.downloaded.Load(), -1, time.Since(reader.startedAt).Seconds(), 1)
	progress.SegmentsDone = int(reader.segmentsDone.Load())
	progress.SegmentsTotal = reader.totalSegs
	return progress
}

func (reader *ismStreamReader) Read(target []byte) (int, error) {
	count, err := reader.pipeReader.Read(target)
	if count > 0 {
		reader.downloaded.Add(int64(count))
		reader.request.emit(media.EventProgress, "", reader.Progress(), nil)
	}
	if err != nil && !errors.Is(err, io.EOF) && isBrokenPipe(err) {
		_ = reader.Close()
		return count, media.Wrap(media.ErrCanceled, "ism", reader.request.Format.URL, "ISM pipe closed by reader", err)
	}
	return count, err
}

func (reader *ismStreamReader) Close() error {
	var closeErr error
	reader.closeOnce.Do(func() {
		reader.cancel()
		closeErr = reader.pipeReader.Close()
		_ = reader.pipeWriter.Close()
	})
	return closeErr
}

func (reader *ismStreamReader) run(ctx context.Context, client transport.Doer, initHeader []byte, segments []manifest.ISMStreamSegment) {
	var skippedBytes int64
	if err := writeAllWithSkip(reader.pipeWriter, initHeader, &skippedBytes, reader.request.StartByte); err != nil {
		_ = reader.pipeWriter.CloseWithError(err)
		return
	}

	window := reader.request.Concurrency
	if window < 1 {
		window = 1
	}
	if window > len(segments) {
		window = len(segments)
	}

	type segmentOutcome struct {
		data []byte
		err  error
	}

	var mutex sync.Mutex
	condition := sync.NewCond(&mutex)
	results := make(map[int]segmentOutcome, window)
	nextSchedule := 0
	nextEmit := 0
	var fatalErr error

	workerCtx, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()

	var waitGroup sync.WaitGroup
	for worker := 0; worker < window; worker++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for {
				mutex.Lock()
				for fatalErr == nil && nextSchedule < len(segments) && nextSchedule-nextEmit >= window {
					condition.Wait()
				}
				if fatalErr != nil || nextSchedule >= len(segments) {
					mutex.Unlock()
					return
				}
				index := nextSchedule
				nextSchedule++
				mutex.Unlock()

				data, err := fetchSegmentWithRetry(workerCtx, client, segments[index].URL, reader.request.Format.Headers, 0, 0, false, reader.request.MaxRetries)
				mutex.Lock()
				if err != nil {
					if fatalErr == nil {
						fatalErr = err
						cancelWorkers()
					}
				} else {
					results[index] = segmentOutcome{data: data}
				}
				condition.Broadcast()
				mutex.Unlock()
			}
		}()
	}

	var writeErr error
	for nextEmit < len(segments) {
		mutex.Lock()
		for {
			if outcome, ready := results[nextEmit]; ready {
				delete(results, nextEmit)
				nextEmit++
				condition.Broadcast()
				mutex.Unlock()
				if err := writeAllWithSkip(reader.pipeWriter, outcome.data, &skippedBytes, reader.request.StartByte); err != nil {
					writeErr = err
					break
				}
				reader.segmentsDone.Add(1)
				break
			}
			if fatalErr != nil {
				writeErr = fatalErr
				mutex.Unlock()
				break
			}
			condition.Wait()
		}
		if writeErr != nil {
			cancelWorkers()
			mutex.Lock()
			condition.Broadcast()
			mutex.Unlock()
			break
		}
	}

	waitGroup.Wait()
	if writeErr != nil {
		_ = reader.pipeWriter.CloseWithError(writeErr)
		return
	}
	_ = reader.pipeWriter.Close()
}

// buildMinimalPIFFHeader constructs an ISO BMFF ftyp + moov initialization segment
// suitable for Smooth Streaming fragmented playback.
func buildMinimalPIFFHeader(timeScale int64, streamType string, level manifest.ISMQualityLevel) []byte {
	if timeScale <= 0 {
		timeScale = 10000000
	}
	ftypPayload := make([]byte, 0, 20)
	ftypPayload = append(ftypPayload, []byte("isml")...)
	ftypPayload = binary.BigEndian.AppendUint32(ftypPayload, 1)
	ftypPayload = append(ftypPayload, []byte("piffiso2")...)
	ftyp := mp4Box("ftyp", ftypPayload)

	var mvhd bytes.Buffer
	_ = binary.Write(&mvhd, binary.BigEndian, uint64(0)) // creation + modification
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(timeScale))
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0))          // duration
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(0x00010000)) // rate 1.0
	_ = binary.Write(&mvhd, binary.BigEndian, uint16(0x0100))     // volume 1.0
	mvhd.Write(make([]byte, 10))                                  // reserved
	mvhd.Write(mp4UnityMatrix())
	mvhd.Write(make([]byte, 24)) // pre_defined
	_ = binary.Write(&mvhd, binary.BigEndian, uint32(2))

	handlerType := "vide"
	if strings.EqualFold(streamType, "audio") {
		handlerType = "soun"
	}

	var tkhd bytes.Buffer
	_ = binary.Write(&tkhd, binary.BigEndian, uint64(0))
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(1)) // track_id
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))
	tkhd.Write(make([]byte, 8))
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0x0100))
	_ = binary.Write(&tkhd, binary.BigEndian, uint16(0))
	tkhd.Write(mp4UnityMatrix())
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(level.MaxWidth)<<16)
	_ = binary.Write(&tkhd, binary.BigEndian, uint32(level.MaxHeight)<<16)

	var hdlr bytes.Buffer
	_ = binary.Write(&hdlr, binary.BigEndian, uint32(0))
	hdlr.WriteString(handlerType)
	hdlr.Write(make([]byte, 12))
	hdlr.WriteString(streamType)
	hdlr.WriteByte(0)

	var mdhd bytes.Buffer
	_ = binary.Write(&mdhd, binary.BigEndian, uint64(0))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(timeScale))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(0))
	_ = binary.Write(&mdhd, binary.BigEndian, uint32(0x55C40000)) // und

	// Store raw FourCC + codec private data descriptor placeholder inside stsd.
	codecData, _ := hex.DecodeString(strings.TrimSpace(level.CodecPrivateData))
	var stsd bytes.Buffer
	_ = binary.Write(&stsd, binary.BigEndian, uint32(0))
	if len(codecData) > 0 {
		fourCC := level.FourCC
		if len(fourCC) != 4 {
			fourCC = "avc1"
		}
		_ = binary.Write(&stsd, binary.BigEndian, uint32(1))
		stsd.Write(mp4Box(fourCC, codecData))
	} else {
		_ = binary.Write(&stsd, binary.BigEndian, uint32(0))
	}

	stbl := mp4Box("stbl", mp4FullBox("stsd", 0, 0, stsd.Bytes()))
	minf := mp4Box("minf", stbl)
	mdia := mp4Box("mdia", bytes.Join([][]byte{
		mp4FullBox("mdhd", 0, 0, mdhd.Bytes()),
		mp4FullBox("hdlr", 0, 0, hdlr.Bytes()),
		minf,
	}, nil))
	trak := mp4Box("trak", bytes.Join([][]byte{
		mp4FullBox("tkhd", 0, 0x07, tkhd.Bytes()),
		mdia,
	}, nil))

	var trex bytes.Buffer
	_ = binary.Write(&trex, binary.BigEndian, uint32(1)) // track_id
	_ = binary.Write(&trex, binary.BigEndian, uint32(1)) // default_sample_description_index
	trex.Write(make([]byte, 12))
	mvex := mp4Box("mvex", mp4FullBox("trex", 0, 0, trex.Bytes()))

	moov := mp4Box("moov", bytes.Join([][]byte{
		mp4FullBox("mvhd", 0, 0, mvhd.Bytes()),
		trak,
		mvex,
	}, nil))

	return append(ftyp, moov...)
}

func mp4Box(boxType string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], boxType)
	copy(out[8:], payload)
	return out
}

func mp4FullBox(boxType string, version byte, flags uint32, payload []byte) []byte {
	full := make([]byte, 4+len(payload))
	full[0] = version
	full[1] = byte(flags >> 16)
	full[2] = byte(flags >> 8)
	full[3] = byte(flags)
	copy(full[4:], payload)
	return mp4Box(boxType, full)
}

func mp4UnityMatrix() []byte {
	var matrix bytes.Buffer
	for _, value := range []uint32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000} {
		_ = binary.Write(&matrix, binary.BigEndian, value)
	}
	return matrix.Bytes()
}
