package asr

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

type Utterance struct {
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

var (
	reTimeArrow = regexp.MustCompile(`(\d{1,2}:)?\d{2}:\d{2}[.,]\d{1,3}\s*-->\s*(\d{1,2}:)?\d{2}:\d{2}[.,]\d{1,3}`)
	reCueTag    = regexp.MustCompile(`<[^>]+>`)
	reSpaces    = regexp.MustCompile(`\s+`)
)

// ParseSubtitleFile parses WebVTT (.vtt) or SubRip (.srt) transcript files
// exported from Panopto, Echo360, Zoom, or Canvas Kaltura into timestamped utterances.
func ParseSubtitleFile(raw string) ([]Utterance, error) {
	cleaned := strings.TrimPrefix(raw, "\ufeff")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	lines := strings.Split(cleaned, "\n")

	var out []Utterance
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.Contains(line, "-->") || !reTimeArrow.MatchString(line) {
			continue
		}
		parts := strings.SplitN(line, "-->", 2)
		startMS, ok1 := parseTimestampMS(strings.TrimSpace(parts[0]))
		endField := strings.Fields(strings.TrimSpace(parts[1]))
		if len(endField) == 0 {
			continue
		}
		endMS, ok2 := parseTimestampMS(endField[0])
		if !ok1 || !ok2 {
			continue
		}
		if endMS < startMS {
			endMS = startMS
		}

		var textParts []string
		for i+1 < len(lines) {
			next := strings.TrimSpace(lines[i+1])
			if next == "" {
				break
			}
			i++
			// Skip VTT NOTE/STYLE metadata blocks or bare cue index lines.
			if strings.HasPrefix(next, "NOTE") || strings.HasPrefix(next, "STYLE") {
				continue
			}
			stripped := strings.TrimSpace(reSpaces.ReplaceAllString(reCueTag.ReplaceAllString(next, " "), " "))
			if stripped != "" {
				textParts = append(textParts, stripped)
			}
		}
		text := strings.TrimSpace(strings.Join(textParts, " "))
		if text == "" {
			continue
		}
		out = append(out, Utterance{StartMS: startMS, EndMS: endMS, Text: text})
	}
	if len(out) == 0 {
		return nil, errors.New("no valid VTT or SRT cues found")
	}
	return out, nil
}

func parseTimestampMS(raw string) (int64, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), ",", ".")
	dotParts := strings.Split(norm, ".")
	if len(dotParts) != 2 {
		return 0, false
	}
	msStr := dotParts[1]
	for len(msStr) < 3 {
		msStr += "0"
	}
	if len(msStr) > 3 {
		msStr = msStr[:3]
	}
	ms, err := strconv.ParseInt(msStr, 10, 64)
	if err != nil {
		return 0, false
	}
	hms := strings.Split(dotParts[0], ":")
	var h, m, s int64
	switch len(hms) {
	case 2:
		m, err = strconv.ParseInt(hms[0], 10, 64)
		if err != nil {
			return 0, false
		}
		s, err = strconv.ParseInt(hms[1], 10, 64)
		if err != nil {
			return 0, false
		}
	case 3:
		h, err = strconv.ParseInt(hms[0], 10, 64)
		if err != nil {
			return 0, false
		}
		m, err = strconv.ParseInt(hms[1], 10, 64)
		if err != nil {
			return 0, false
		}
		s, err = strconv.ParseInt(hms[2], 10, 64)
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return ((h*3600+m*60+s)*1000 + ms), true
}

// DetectAudioContentType checks magic bytes and returns a safe extension and MIME type.
func DetectAudioContentType(header []byte) (ext string, mime string, ok bool) {
	if len(header) < 4 {
		return "", "", false
	}
	switch {
	case len(header) >= 12 && bytes.Equal(header[0:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WAVE")):
		return ".wav", "audio/wav", true
	case bytes.Equal(header[0:4], []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return ".webm", "audio/webm", true
	case bytes.Equal(header[0:4], []byte("OggS")):
		return ".ogg", "audio/ogg", true
	case bytes.Equal(header[0:4], []byte("fLaC")):
		return ".flac", "audio/flac", true
	case bytes.Equal(header[0:3], []byte("ID3")) || (header[0] == 0xFF && (header[1]&0xE0) == 0xE0):
		return ".mp3", "audio/mpeg", true
	case len(header) >= 8 && bytes.Equal(header[4:8], []byte("ftyp")):
		return ".m4a", "audio/mp4", true
	default:
		return "", "", false
	}
}
