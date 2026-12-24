package asr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dongruncoder/lecture-lens/go-core/internal/llm"
	"github.com/dongruncoder/lecture-lens/go-core/internal/repo"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type BailianHotword struct {
	Text   string `json:"text"`
	Lang   string `json:"lang,omitempty"`
	Weight int    `json:"weight"`
}

type bailianVocabulary struct {
	ID     string           `json:"vocabulary_id"`
	Status string           `json:"status"`
	Model  string           `json:"target_model"`
	Words  []BailianHotword `json:"vocabulary"`
	List   []struct {
		ID     string `json:"vocabulary_id"`
		Status string `json:"status"`
	} `json:"vocabulary_list"`
}

// Vocabulary manages a dedicated remote vocabulary for a stable local course ID.
// Query the actual cloud entries before using a previously-created list, so a
// Core restart or a provider response lost in transit cannot silently use stale terms.
func (c *BailianClient) Vocabulary(ctx context.Context, apiKey, name string, entries []BailianHotword) (string, error) {
	words := normalizeBailianHotwords(entries)
	if len(words) == 0 {
		return "", nil
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.TrimSpace(apiKey) == "" || !validBailianEndpoint(c.apiBase, "https", "http") {
		return "", errors.New("Bailian glossary configuration is incomplete")
	}
	digest := sha256.Sum256([]byte(bailianModel + "\x00" + name))
	prefix := "l" + hex.EncodeToString(digest[:5])[:9]
	c.vocabularyMu.Lock()
	defer c.vocabularyMu.Unlock()
	list, err := c.vocabularyRequest(ctx, apiKey, map[string]any{
		"action": "list_vocabulary", "prefix": prefix, "page_index": 0, "page_size": 50,
	})
	if err != nil {
		return "", err
	}
	var ownedID string
	for _, item := range list.List {
		if !strings.HasPrefix(item.ID, "vocab-"+prefix+"-") {
			continue
		}
		current, err := c.vocabularyRequest(ctx, apiKey, map[string]any{
			"action": "query_vocabulary", "vocabulary_id": item.ID,
		})
		if err != nil {
			return "", err
		}
		if current.Model != bailianModel {
			continue
		}
		if slices.Equal(normalizeBailianHotwords(current.Words), words) {
			if current.Status == "OK" {
				return item.ID, nil
			}
			return c.waitForVocabulary(ctx, apiKey, item.ID, words)
		}
		if ownedID == "" {
			ownedID = item.ID
		}
	}
	if ownedID != "" {
		if _, err := c.vocabularyRequest(ctx, apiKey, map[string]any{
			"action": "update_vocabulary", "vocabulary_id": ownedID, "vocabulary": words,
		}); err != nil {
			return "", err
		}
		return c.waitForVocabulary(ctx, apiKey, ownedID, words)
	}
	created, err := c.vocabularyRequest(ctx, apiKey, map[string]any{
		"action": "create_vocabulary", "target_model": bailianModel, "prefix": prefix, "vocabulary": words,
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(created.ID) == "" {
		return "", errors.New("Bailian vocabulary identifier missing")
	}
	return c.waitForVocabulary(ctx, apiKey, created.ID, words)
}

// A successful create or update acknowledges the request. A stream can use
// its new words only after the provider publishes the expected vocabulary.
func (c *BailianClient) waitForVocabulary(ctx context.Context, apiKey, id string, words []BailianHotword) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err := c.vocabularyRequest(ctx, apiKey, map[string]any{"action": "query_vocabulary", "vocabulary_id": id})
		if err != nil {
			return "", err
		}
		if current.Model == bailianModel && current.Status == "OK" && slices.Equal(normalizeBailianHotwords(current.Words), words) {
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", errors.New("Bailian vocabulary is not ready")
		case <-ticker.C:
		}
	}
}

func normalizeBailianHotwords(entries []BailianHotword) []BailianHotword {
	words := make([]BailianHotword, 0, min(len(entries), 2000))
	seen := make(map[string]bool)
	for _, entry := range entries {
		entry.Text = strings.Join(strings.Fields(entry.Text), " ")
		if entry.Text == "" || strings.IndexFunc(entry.Text, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			continue
		}
		if strings.IndexFunc(entry.Text, func(r rune) bool { return r > 127 }) >= 0 {
			if utf8.RuneCountInString(entry.Text) > 15 {
				continue
			}
		} else if len(strings.Fields(entry.Text)) > 7 || len(entry.Text) > 256 {
			continue
		}
		switch entry.Lang {
		case "zh", "en", "ja":
		default:
			entry.Lang = ""
		}
		if entry.Weight == 0 {
			entry.Weight = 4
		}
		entry.Weight = min(5, max(1, entry.Weight))
		key := entry.Lang + "\x00" + entry.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		words = append(words, entry)
		if len(words) == 2000 {
			break
		}
	}
	slices.SortFunc(words, func(left, right BailianHotword) int {
		if diff := strings.Compare(left.Lang, right.Lang); diff != 0 {
			return diff
		}
		return strings.Compare(left.Text, right.Text)
	})
	return words
}

func (c *BailianClient) vocabularyRequest(ctx context.Context, apiKey string, input map[string]any) (bailianVocabulary, error) {
	var empty bailianVocabulary
	base := c.apiBase
	if !strings.HasSuffix(base, "/api/v1") {
		base += "/api/v1"
	}
	body, err := json.Marshal(map[string]any{"model": "speech-biasing", "input": input})
	if err != nil {
		return empty, errors.New("invalid Bailian vocabulary request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/services/audio/asr/customization", bytes.NewReader(body))
	if err != nil {
		return empty, errors.New("invalid Bailian vocabulary endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Content-Type", "application/json")
	permit, err := c.Quota.Acquire(ctx, llm.Route{Provider: "bailian", Capability: "vocabulary"}, apiKey, "interactive")
	if err != nil {
		return empty, err
	}
	start := time.Now()
	row := repo.UsageLog{Provider: "bailian", Model: "speech-biasing", Capability: "vocabulary", FeatureTag: "asr_vocabulary", RequestKind: "realtime", UsageSource: "missing", Status: "network_error"}
	defer func() { c.Meter.record(row, start) }()
	resp, err := c.http.Do(req)
	defer permit.FinishHTTP(resp)
	if err != nil {
		return empty, errors.New("Bailian vocabulary service unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		row.Status = fmt.Sprintf("http_%d", resp.StatusCode)
		return empty, fmt.Errorf("Bailian vocabulary request refused (HTTP %d)", resp.StatusCode)
	}
	var result struct {
		Output *bailianVocabulary `json:"output"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024*1024)).Decode(&result); err != nil || result.Output == nil {
		row.Status = "invalid_response"
		return empty, errors.New("invalid Bailian vocabulary response")
	}
	row.Status = "ok"
	return *result.Output, nil
}
