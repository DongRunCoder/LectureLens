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
