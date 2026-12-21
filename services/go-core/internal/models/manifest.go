package models

import (
	"bytes"
	"crypto/ed25519"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

//go:embed manifest.json
var manifest []byte
var invalid = errors.New("invalid model or manifest")

type fileSpec struct {
	Name   string
	Size   int64
	SHA256 string
}
type modelSpec struct {
	ID, Repo, Revision string
	Files              []fileSpec
}
type catalog struct {
	Mirrors, Redirects []string
	Models             []modelSpec
}

func validManifest(data []byte) bool {
	pub, _ := hex.DecodeString("a26dd5c2d1eaa5cb8e989f8c32bfac0811d7ee86a17799e293638ae02057ae20")
	sig, _ := hex.DecodeString("b662cad9afdccb9e1d53e2a0a0418b882d702752d65e6e4b7e8b0fad857881d042a5857092fd479bb3607c616ab838d63b523ba1f8b3b5e8c36cc34b26205601")
	return ed25519.Verify(pub, bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), sig)
}
func safe(part string) bool {
	return filepath.IsLocal(part) && filepath.Base(part) == part && part != "." && !strings.ContainsAny(part, "\\/:?#%")
}
func New(data string, transport http.RoundTripper, ready func()) (*Manager, error) {
	var c catalog
	if !validManifest(manifest) || json.Unmarshal(manifest, &c) != nil {
		return nil, invalid
	}
	m := &Manager{base: filepath.Join(data, "models"), catalog: c, ready: ready, running: map[string]*task{}, events: map[string]Progress{}, mirrors: map[string]string{}, subs: map[chan Progress]bool{}}
	for _, spec := range c.Models {
		if !safe(spec.ID) {
			return nil, invalid
		}
		for _, f := range spec.Files {
			if !safe(f.Name) || len(f.SHA256) != 64 || f.Size <= 0 {
				return nil, invalid
			}
		}
	}
	for _, origin := range c.Mirrors {
		if !strings.HasPrefix(origin, "https://") {
			return nil, invalid
		}
		m.mirrors[origin] = "unknown"
	}
	m.client = &http.Client{Transport: transport, Timeout: 90 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 || req.URL.Scheme != "https" || req.URL.User != nil || !slices.Contains(c.Redirects, req.URL.Host) {
			return invalid
		}
		return nil
	}}
	return m, nil
}
func (m *Manager) find(id string) (modelSpec, error) {
	for _, s := range m.catalog.Models {
		if s.ID == id {
			return s, nil
		}
	}
	return modelSpec{}, invalid
}
