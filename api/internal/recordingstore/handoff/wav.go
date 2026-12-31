package handoff

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// maxWAVHeaderScan bounds how many non-data metadata bytes we skip before
	// rejecting a malformed WAV file.
	maxWAVHeaderScan = 1 << 20 // 1 MiB
	maxChunkSkip     = 1 << 20
	// maxWAVDurationMS caps computed duration to fit well within INT4 and
	// defend against corrupt headers claiming huge byte counts at tiny rates.
	maxWAVDurationMS = 24 * 60 * 60 * 1000 // 24 h
	wavUnknownSize   = 0xFFFFFFFF
)

// ErrInvalidWAV reports a spool file whose RIFF/WAVE header is missing,
// truncated, or has a zero byte rate.
var ErrInvalidWAV = errors.New("handoff: invalid WAV header")

// ParseWAVDurationMS parses a RIFF/WAVE stream's fmt and data chunks and
// returns the audio duration in milliseconds (pbx-voicemail task 3.6,
// design D12). It streams only the header and skips any metadata chunks
// before the data chunk.
func ParseWAVDurationMS(r io.Reader) (int, error) {
	return ParseWAVDurationMSWithSize(r, -1)
}

// ParseWAVDurationMSWithSize is ParseWAVDurationMS with the known spool file
// size in bytes (negative when unknown). For a partial WAV left by an engine
// crash before header finalisation (data chunk size 0 or 0xFFFFFFFF, or
// larger than the file), it falls back to / clamps against fileSize minus
// the data offset and caps the result at maxWAVDurationMS.
func ParseWAVDurationMSWithSize(r io.Reader, fileSize int64) (int, error) {
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil {
		return 0, fmt.Errorf("%w: read RIFF header: %w", ErrInvalidWAV, err)
	}
	if string(riff[0:4]) != "RIFF" || string(riff[8:12]) != "WAVE" {
		return 0, fmt.Errorf("%w: missing RIFF/WAVE magic", ErrInvalidWAV)
	}

	var (
		byteRate uint32
		hasFmt   bool
		scanned  int64
	)
	for scanned < maxWAVHeaderScan {
		chunkID, chunkSize, err := readWAVChunkHeader(r)
		if err != nil {
			return 0, err
		}
		scanned += 8

		switch chunkID {
		case "fmt ":
			br, n, err := readWAVFmtChunk(r, chunkSize)
			if err != nil {
				return 0, err
			}
			byteRate, hasFmt = br, true
			scanned += n
		case "data":
			if !hasFmt {
				return 0, fmt.Errorf("%w: data chunk before fmt chunk", ErrInvalidWAV)
			}
			dataOffset := 12 + scanned
			dataBytes := effectiveWAVDataBytes(chunkSize, fileSize, dataOffset)
			ms := (dataBytes * 1000) / int64(byteRate)
			if ms > maxWAVDurationMS {
				ms = maxWAVDurationMS
			}
			return int(ms), nil
		default:
			n, err := skipWAVChunk(r, chunkID, chunkSize, maxWAVHeaderScan-scanned)
			if err != nil {
				return 0, err
			}
			scanned += n
		}
	}
	return 0, fmt.Errorf("%w: data chunk not found within header limit", ErrInvalidWAV)
}

func effectiveWAVDataBytes(headerSize uint32, fileSize, dataOffset int64) int64 {
	if fileSize >= dataOffset {
		avail := fileSize - dataOffset
		if headerSize == 0 || headerSize == wavUnknownSize || int64(headerSize) > avail {
			return avail
		}
	}
	return int64(headerSize)
}

func readWAVChunkHeader(r io.Reader) (string, uint32, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return "", 0, fmt.Errorf("%w: read chunk header: %w", ErrInvalidWAV, err)
	}
	return string(hdr[0:4]), binary.LittleEndian.Uint32(hdr[4:8]), nil
}

func readWAVFmtChunk(r io.Reader, chunkSize uint32) (uint32, int64, error) {
	if chunkSize < 16 || chunkSize > maxChunkSkip {
		return 0, 0, fmt.Errorf("%w: invalid fmt chunk size %d", ErrInvalidWAV, chunkSize)
	}
	buf := make([]byte, chunkSize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, 0, fmt.Errorf("%w: read fmt chunk: %w", ErrInvalidWAV, err)
	}
	byteRate := binary.LittleEndian.Uint32(buf[8:12])
	if byteRate == 0 {
		return 0, 0, fmt.Errorf("%w: zero byte rate", ErrInvalidWAV)
	}
	readBytes := int64(chunkSize)
	if chunkSize%2 == 1 {
		if _, err := io.CopyN(io.Discard, r, 1); err != nil {
			return 0, 0, fmt.Errorf("%w: skip fmt pad: %w", ErrInvalidWAV, err)
		}
		readBytes++
	}
	return byteRate, readBytes, nil
}

func skipWAVChunk(r io.Reader, chunkID string, chunkSize uint32, remaining int64) (int64, error) {
	skip := int64(chunkSize)
	if chunkSize%2 == 1 {
		skip++
	}
	if skip > maxChunkSkip || skip > remaining {
		return 0, fmt.Errorf("%w: oversized metadata chunk %q (%d bytes)", ErrInvalidWAV, chunkID, chunkSize)
	}
	if _, err := io.CopyN(io.Discard, r, skip); err != nil {
		return 0, fmt.Errorf("%w: skip chunk %q: %w", ErrInvalidWAV, chunkID, err)
	}
	return skip, nil
}
