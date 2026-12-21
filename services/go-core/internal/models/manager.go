package models

import (
	"context"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

type Progress struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Downloaded int64  `json:"downloaded_bytes"`
	Total      int64  `json:"total_bytes"`
	Mirror     string `json:"mirror,omitempty"`
	Installed  bool   `json:"installed"`
}
type task struct {
	cancel context.CancelFunc
	done   chan struct{}
}
type Manager struct {
	base    string
	catalog catalog
	ready   func()
	client  *http.Client
	mu      sync.Mutex
	running map[string]*task
	events  map[string]Progress
	mirrors map[string]string
	subs    map[chan Progress]bool
	closed  bool
}

func (m *Manager) path(id string) string { return filepath.Join(m.base, id) }
func directory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}
func (m *Manager) ensureDir() error {
	if err := os.MkdirAll(m.base, 0700); err != nil {
		return err
	}
	if !directory(m.base) {
		return invalid
	}
	return nil
}
func (m *Manager) mirrorStatus(name, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mirrors[name] = status
}
func (m *Manager) Subscribe() (chan Progress, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan Progress, 32)
	m.subs[ch] = true
	return ch, func() { m.mu.Lock(); defer m.mu.Unlock(); delete(m.subs, ch) }
}
func (m *Manager) emit(p Progress) { m.mu.Lock(); defer m.mu.Unlock(); m.publish(p) }
func (m *Manager) publish(p Progress) {
	m.events[p.ID] = p
	for ch := range m.subs {
		select {
		case ch <- p:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- p
		}
	}
}
func (m *Manager) status(s modelSpec) Progress {
	p := m.events[s.ID]
	p.ID = s.ID
	if p.State == "" {
		p.State = "available"
	}
	p.Total = 0
	installed := directory(m.base) && directory(m.path(s.ID))
	for _, f := range s.Files {
		p.Total += f.Size
		if installed {
			info, err := os.Lstat(filepath.Join(m.path(s.ID), f.Name))
			installed = err == nil && info.Mode().IsRegular() && info.Size() == f.Size
		}
	}
	p.Installed = installed
	if installed {
		p.State = "installed"
		p.Downloaded = p.Total
	}
	return p
}
func (m *Manager) Catalog() ([]Progress, map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var items []Progress
	for _, s := range m.catalog.Models {
		items = append(items, m.status(s))
	}
	return items, maps.Clone(m.mirrors)
}
func (m *Manager) Start(id string) error {
	s, err := m.find(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return invalid
	}
	p := m.status(s)
	if p.Installed || m.running[id] != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &task{cancel, make(chan struct{})}
	m.running[id] = job
	p.State = "downloading"
	m.publish(p)
	go func() {
		defer close(job.done)
		defer cancel()
		err := m.download(ctx, s, &p)
		if err != nil {
			p.State = "failed"
			if ctx.Err() != nil {
				p.State = "paused"
			}
		} else {
			p.State = "installed"
			p.Installed = true
		}
		m.mu.Lock()
		delete(m.running, id)
		m.publish(p)
		m.mu.Unlock()
		if p.Installed && m.ready != nil {
			m.ready()
		}
	}()
	return nil
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	tasks := maps.Clone(m.running)
	m.mu.Unlock()
	for _, t := range tasks {
		t.cancel()
		<-t.done
	}
}
func (m *Manager) Cancel(id string) error {
	if _, err := m.find(id); err != nil {
		return err
	}
	m.mu.Lock()
	job := m.running[id]
	m.mu.Unlock()
	if job != nil {
		job.cancel()
		<-job.done
	}
	return nil
}
func (m *Manager) Delete(id string) error {
	s, err := m.find(id)
	if err != nil {
		return err
	}
	if err := m.Cancel(id); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running[id] != nil {
		return invalid
	}
	if err := m.ensureDir(); err != nil {
		return err
	}
	// Delete only known files. Never recurse through an arbitrary directory.
	for _, path := range []string{m.path(id), m.path(id + ".partial")} {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		}
		if !directory(path) {
			return invalid
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			return err
		}
		for _, f := range s.Files {
			if err := root.Remove(f.Name); err != nil && !os.IsNotExist(err) {
				root.Close()
				return err
			}
		}
		root.Close()
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	m.publish(Progress{ID: id, State: "available"})
	return nil
}
