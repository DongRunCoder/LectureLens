package asr

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

var ErrInvalidWAV = errors.New("invalid WAV")
var ErrCompressedWAV = errors.New("WAV needs a codec probe")

// WAVDurationMS measures uncompressed WAV sample frames without requiring Python.
func WAVDurationMS(audio []byte) (int64, error) {
	return WAVFileDurationMS(bytes.NewReader(audio), int64(len(audio)))
}

func WAVFileDurationMS(audio io.ReaderAt, fileSize int64) (int64, error) {
	var header [12]byte
	if fileSize < 12 || !readWAVHeader(audio, header[:], 0) || string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return 0, ErrInvalidWAV
	}
	end := int64(binary.LittleEndian.Uint32(header[4:8])) + 8
	if end > fileSize || end < 12 {
		return 0, ErrInvalidWAV
	}
	var format uint16
	var sampleRate, align, dataSize int64
	for at := int64(12); at < end; {
		var chunk [8]byte
		if end-at < 8 || !readWAVHeader(audio, chunk[:], at) {
			return 0, ErrInvalidWAV
		}
		kind := string(chunk[:4])
		size := int64(binary.LittleEndian.Uint32(chunk[4:]))
		at += 8
		if size > end-at {
			return 0, ErrInvalidWAV
		}
		switch kind {
		case "fmt ":
			var f [40]byte
			if size < 16 || !readWAVHeader(audio, f[:min(size, 40)], at) {
				return 0, ErrInvalidWAV
			}
			format = binary.LittleEndian.Uint16(f[:])
			if format == 0xfffe && size >= 40 {
				format = binary.LittleEndian.Uint16(f[24:])
			}
			channels := int64(binary.LittleEndian.Uint16(f[2:]))
			sampleRate = int64(binary.LittleEndian.Uint32(f[4:]))
			align = int64(binary.LittleEndian.Uint16(f[12:]))
			bits := int64(binary.LittleEndian.Uint16(f[14:]))
			if (format == 1 || format == 3) && (channels == 0 || bits == 0 || align != channels*((bits+7)/8)) {
				return 0, ErrInvalidWAV
			}
		case "data":
			dataSize += size
		}
		at += size
		if size%2 != 0 && at < end {
			at++ // RIFF pads odd chunks to an even boundary.
		}
	}
	if format == 0 || sampleRate == 0 || align == 0 || dataSize == 0 {
		return 0, ErrInvalidWAV
	}
	if format != 1 && format != 3 {
		return 0, ErrCompressedWAV
	}
	if dataSize%align != 0 {
		return 0, ErrInvalidWAV
	}
	return max(1, (dataSize/align*1000+sampleRate/2)/sampleRate), nil
}

func readWAVHeader(r io.ReaderAt, b []byte, at int64) bool {
	_, err := r.ReadAt(b, at)
	return err == nil
}
