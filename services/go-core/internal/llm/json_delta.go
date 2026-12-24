package llm

import (
	"encoding/json"
	"strings"
)

// StringField returns the unescaped available prefix of a streamed JSON string,
// withholding a trailing incomplete escape until the next frame arrives.
func StringField(raw, key string) string {
	_, tail, ok := strings.Cut(raw, `"`+key+`"`)
	if !ok {
		return ""
	}
	tail = strings.TrimSpace(tail)
	if !strings.HasPrefix(tail, ":") {
		return ""
	}
	tail = strings.TrimSpace(tail[1:])
	if !strings.HasPrefix(tail, `"`) {
		return ""
	}
	var value string
	if json.NewDecoder(strings.NewReader(tail)).Decode(&value) == nil {
		return value
	}
	for cut := 0; cut <= 6 && len(tail) > cut; cut++ {
		if json.Unmarshal([]byte(tail[:len(tail)-cut]+`"`), &value) == nil {
			return strings.TrimSuffix(value, "�")
		}
	}
	return ""
}

// TranslationStream tracks JSON tokens across frames. Only direct entries
// of the translations array can supply an ID and its associated text.
type TranslationStream struct {
	depth                                 int
	array, quoted, escaped, key, disabled bool
	field, id, zh, shown                  string
	token                                 []byte
}

func (s *TranslationStream) Push(chunk string) map[string]string {
	changes := make(map[string]string)
	emit := func() {
		if s.id != "" && len(s.zh) > len(s.shown) && strings.HasPrefix(s.zh, s.shown) {
			changes[s.id] += s.zh[len(s.shown):]
			s.shown = s.zh
		}
	}
	if s.disabled {
		return changes
	}
	for i := 0; i < len(chunk); i++ {
		b := chunk[i]
		if s.quoted {
			s.token = append(s.token, b)
			if len(s.token) > 64<<10 {
				s.disabled = true
				break
			}
			if s.escaped {
				s.escaped = false
				continue
			}
			if b == '\\' {
				s.escaped = true
				continue
			}
			if b != '"' {
				continue
			}
			s.quoted = false
			var value string
			if json.Unmarshal(s.token, &value) != nil {
				s.disabled = true
				break
			}
			if s.key {
				s.field = value
				s.key = false
				continue
			}
			if s.array && s.depth == 3 {
				switch s.field {
				case "id":
					s.id = value
				case "zh":
					s.zh = value
				}
				emit()
			}
			continue
		}
		switch b {
		case '"':
			s.token = append(s.token[:0], b)
			s.quoted = true
		case '[', '{':
			if s.depth == 1 && b == '[' && s.field == "translations" {
				s.array = true
			}
			if s.depth == 2 && s.array && b == '{' {
				s.id, s.zh, s.shown = "", "", ""
			}
			s.depth++
			s.field = ""
			s.key = b == '{'
		case '}', ']':
			if s.depth == 2 {
				s.array = false
			}
			s.depth--
			s.field = ""
			s.key = false
		case ',':
			s.key = true
			s.field = ""
		}
	}
	// Keep incomplete escapes and Unicode pairs buffered. A future frame
	// completes them. Only the currently open value is inspected.
	if s.quoted && !s.key && s.depth == 3 && s.array && s.field == "zh" {
		for cut := 0; cut <= 6 && cut < len(s.token); cut++ {
			n := len(s.token) - cut
			quoted := make([]byte, n+1)
			copy(quoted, s.token[:n])
			quoted[n] = '"'
			var value string
			if json.Unmarshal(quoted, &value) == nil {
				s.zh = strings.TrimRight(value, "�")
				emit()
				break
			}
		}
	}
	return changes
}
