package llm

import "testing"

func TestTranslationPrefixesEscapedReorderedAndFragmented(t *testing.T) {
	raw := `{"translations":[{"zh":"先\\frac{a}{b} \"id\"","id":"later"},{"id":"early","zh":"x } \uD83D\uDE00 \\sqrt{z}"}]}`
	var stream TranslationStream
	got := map[string]string{}
	for i := range len(raw) {
		for id, delta := range stream.Push(raw[i : i+1]) {
			got[id] += delta
		}
	}
	if got["later"] != `先\frac{a}{b} "id"` || got["early"] != `x } 😀 \sqrt{z}` || len(got) != 2 {
		t.Fatal(got)
	}
}

func TestTranslationPrefixesIgnoreUnrelatedObjects(t *testing.T) {
	var stream TranslationStream
	result := stream.Push(`{"example":{"id":"x","zh":"ignore"},"translations":[{"id":"a","zh":"first } and`)
	if len(result) != 1 || result["a"] != "first } and" {
		t.Fatal(result)
	}
	if delta := stream.Push(` more"},{"id":"b","zh":"next"}]}`); delta["a"] != " more" || delta["b"] != "next" {
		t.Fatal(delta)
	}
}
