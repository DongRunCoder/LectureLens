package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

func matches(f *os.File, s fileSpec) bool {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(f, s.Size+1))
	return err == nil && n == s.Size && hex.EncodeToString(sum.Sum(nil)) == s.SHA256
}

// Do not truncate on cancellation. A subsequent transfer must prove the
// exact byte interval and validate the hash of the entire assembled file.
func (m *Manager) fetch(ctx context.Context, root *os.Root, url string, s fileSpec, progress func(int64)) error {
	if info, err := root.Lstat(s.Name); err == nil && !info.Mode().IsRegular() {
		return invalid
	}
	f, err := root.OpenFile(s.Name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if offset >= s.Size {
		if matches(f, s) {
			progress(s.Size)
			return nil
		}
		if err := f.Truncate(0); err != nil {
			return err
		}
		return invalid
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return invalid
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 206:
		if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, s.Size-1, s.Size) {
			return invalid
		}
	case 200:
		if offset > 0 {
			if err := f.Truncate(0); err != nil {
				return err
			}
			if _, err := f.Seek(0, 0); err != nil {
				return err
			}
			offset = 0
		}
	default:
		return invalid
	}
	if resp.ContentLength >= 0 && resp.ContentLength != s.Size-offset {
		return invalid
	}
	buf := make([]byte, 128<<10)
	var last time.Time
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if offset+int64(n) > s.Size {
				return invalid
			}
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			offset += int64(n)
			if time.Since(last) > 200*time.Millisecond {
				progress(offset)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return invalid
		}
	}
	if offset != s.Size {
		return invalid
	}
	if !matches(f, s) {
		_ = f.Truncate(0)
		return invalid
	}
	progress(offset)
	return f.Sync()
}

func (m *Manager) download(ctx context.Context, s modelSpec, p *Progress) error {
	partial := s.ID + ".partial"
	if err := m.ensureDir(); err != nil {
		return err
	}
	dir := m.path(partial)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if !directory(dir) {
		return invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var complete int64
	sources := m.sources(ctx, s)
	for _, spec := range s.Files {
		ok := false
		for _, origin := range sources {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.Mirror = origin
			uri := origin + "/" + s.Repo + "/resolve/" + s.Revision + "/" + spec.Name
			err = m.fetch(ctx, root, uri, spec, func(n int64) { p.Downloaded = complete + n; m.emit(*p) })
			if err == nil {
				ok = true
				break
			}
			m.mirrorStatus(origin, "failed")
		}
		if !ok {
			return invalid
		}
		complete += spec.Size
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := root.Close(); err != nil {
		return err
	}
	return os.Rename(dir, m.path(s.ID))
}

// Race small metadata requests only when the user starts a download.
func (m *Manager) sources(ctx context.Context, s modelSpec) []string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	type result struct {
		url string
		ok  bool
	}
	ch := make(chan result, len(m.catalog.Mirrors))
	for _, url := range m.catalog.Mirrors {
		go func() {
			req, _ := http.NewRequestWithContext(ctx, "HEAD", url+"/"+s.Repo+"/resolve/"+s.Revision+"/config.json", nil)
			resp, err := m.client.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			ch <- result{url, err == nil && resp.StatusCode == 200}
		}()
	}
	var good, bad []string
	for range m.catalog.Mirrors {
		r := <-ch
		if r.ok {
			m.mirrorStatus(r.url, "available")
			good = append(good, r.url)
		} else {
			m.mirrorStatus(r.url, "unavailable")
			bad = append(bad, r.url)
		}
	}
	return append(good, bad...)
}
