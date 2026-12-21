package secrets

import (
	"sort"
	"strings"
)

// Redact removes configured credentials, including nonstandard provider keys,
// from user-controlled artifacts before they are recorded.
func (v *Vault) Redact(text string) string {
	if v == nil {
		return text
	}
	v.mu.RLock()
	var keys []string
	for _, key := range v.keys {
		if key != "" {
			keys = append(keys, key)
		}
	}
	v.mu.RUnlock()
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		text = strings.ReplaceAll(text, k, "[redacted]")
	}
	return text
}
