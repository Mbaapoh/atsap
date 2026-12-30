package handoff

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildTestWAV(sampleRate uint32, durationMS int, extraChunk []byte) []byte {
	const (
		channels      = 1
		bitsPerSample = 16
	)
	byteRate := sampleRate * channels * (bitsPerSample / 8)
	dataSize := uint32((int64(byteRate) * int64(durationMS)) / 1000)
	dataSize -= dataSize % 2

	var body bytes.Buffer
	body.WriteString("WAVE")
	body.WriteString("fmt ")
	_ = binary.Write(&body, binary.LittleEndian, uint32(16))
	_ = binary.Write(&body, binary.LittleEndian, uint16(1))
	_ = binary.Write(&body, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&body, binary.LittleEndian, sampleRate)
	_ = binary.Write(&body, binary.LittleEndian, byteRate)
	_ = binary.Write(&body, binary.LittleEndian, uint16(channels*(bitsPerSample/8)))
	_ = binary.Write(&body, binary.LittleEndian, uint16(bitsPerSample))

	if len(extraChunk) > 0 {
		body.WriteString("LIST")
		_ = binary.Write(&body, binary.LittleEndian, uint32(len(extraChunk)))
		body.Write(extraChunk)
		if len(extraChunk)%2 == 1 {
			body.WriteByte(0)
		}
	}

	body.WriteString("data")
	_ = binary.Write(&body, binary.LittleEndian, dataSize)
	body.Write(make([]byte, dataSize))

	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestParseWAVDurationMS(t *testing.T) {
	cases := []struct {
		name    string
		wav     []byte
		wantMS  int
		wantErr bool
	}{
		{"zero length", buildTestWAV(8000, 0, nil), 0, false},
		{"1.5s under voicemail minimum", buildTestWAV(8000, 1500, nil), 1500, false},
		{"2.0s exact minimum", buildTestWAV(8000, 2000, nil), 2000, false},
		{"5.25s standard Asterisk 8kHz", buildTestWAV(8000, 5250, nil), 5250, false},
		{"extra odd-length LIST metadata chunk", buildTestWAV(8000, 3100, []byte("abc")), 3100, false},
		{"not a WAV", []byte("not-a-riff-header-at-all"), 0, true},
		{"truncated", []byte("RIFF\x24\x00\x00\x00WAVE"), 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseWAVDurationMS(bytes.NewReader(tc.wav))
			if tc.wantErr {
				assert.ErrorIs(t, err, ErrInvalidWAV)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantMS, got)
		})
	}
}
