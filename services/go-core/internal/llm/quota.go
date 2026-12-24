package llm

import (
	"context"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Quota is shared by the clients of a single Core. The sliding minute
// window counts starts, not completions. Never store raw credentials.
type Quota struct {
	mu             sync.Mutex
	maxActive, rpm int
	now            func() time.Time
	buckets        map[string]*quotaBucket
}
type quotaBucket struct {
	active, limit, successes, failures int
	starts                             []time.Time
	until                              time.Time
	waiting                            [3]int
	changed                            chan struct{}
}
type Permit struct {
	q      *Quota
	bucket *quotaBucket
	once   sync.Once
}

func NewQuota(active, rpm int) *Quota {
	return &Quota{maxActive: max(active, 1), rpm: max(rpm, 1), now: time.Now, buckets: map[string]*quotaBucket{}}
}
func quotaDomain(r Route) string {
	switch r.Provider {
	case "custom", "embedding":
		u, err := url.Parse(r.BaseURL)
		if err == nil && u.Host != "" {
			return "gateway:" + strings.ToLower(u.Host)
		}
	case "bailian", "bailian_asr":
		return "qwen"
	case "cloud_asr":
		return "deepgram"
	}
	return r.Provider
}
func (b *quotaBucket) signal() {
	close(b.changed)
	b.changed = make(chan struct{})
}
func (b *quotaBucket) trim(now time.Time) {
	for len(b.starts) > 0 && !b.starts[0].Add(time.Minute).After(now) {
		b.starts = b.starts[1:]
	}
}
func (q *Quota) Acquire(ctx context.Context, r Route, key, kind string) (*Permit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q == nil || key == "" || r.Provider == "ollama" || r.Provider == "lmstudio" {
		return nil, nil
	}
	id := quotaDomain(r) + ":" + hashKey(key)
	tier := 1
	switch kind {
	case "realtime":
		tier = 0
	case "batch":
		tier = 2
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.buckets[id]
	if b == nil {
		if len(q.buckets) > 64 {
			now := q.now()
			for k, v := range q.buckets {
				v.trim(now)
				if v.active == 0 && v.waiting == [3]int{} && len(v.starts) == 0 && !v.until.After(now) {
					delete(q.buckets, k)
				}
			}
		}
		b = &quotaBucket{limit: q.maxActive, changed: make(chan struct{})}
		q.buckets[id] = b
	}
	b.waiting[tier]++
	defer func() { b.waiting[tier]--; b.signal() }()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		now := q.now()
		b.trim(now)
		// Keep at least one concurrent slot and a share of RPM for live
		// traffic even when there is no live request waiting yet.
		slots := max(1, b.limit-tier)
		if b.limit >= 6 && tier > 0 {
			slots--
		}
		rpm := max(1, q.rpm-tier*max(1, q.rpm/8))
		higher := tier > 0 && b.waiting[0] > 0 || tier == 2 && b.waiting[1] > 0
		wake := b.until
		if len(b.starts) >= rpm {
			expires := b.starts[len(b.starts)-rpm].Add(time.Minute)
			if expires.After(wake) {
				wake = expires
			}
		}
		if !higher && b.active < slots && !wake.After(now) {
			b.active++
			b.starts = append(b.starts, now)
			return &Permit{q: q, bucket: b}, nil
		}
		changed := b.changed
		var alarm <-chan time.Time
		var timer *time.Timer
		if wake.After(now) {
			timer = time.NewTimer(wake.Sub(now))
			alarm = timer.C
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		case <-alarm:
		}
		if timer != nil {
			timer.Stop()
		}
		q.mu.Lock()
	}
}

func retryDelay(now time.Time, value string, failures int) time.Duration {
	delay := time.Second << min(failures, 6)
	if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32); err == nil && n >= 0 {
		delay = time.Duration(n) * time.Second
	} else if target, err := http.ParseTime(value); err == nil && target.After(now) {
		delay = target.Sub(now)
	}
	return delay + time.Duration(50+rand.IntN(250))*time.Millisecond
}
func (p *Permit) Finish(status int, retryAfter string) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		q, b := p.q, p.bucket
		q.mu.Lock()
		defer q.mu.Unlock()
		b.active--
		now := q.now()
		switch {
		case status == 429:
			until := now.Add(retryDelay(now, retryAfter, b.failures))
			if until.After(b.until) {
				b.until = until
			}
			b.limit = max(2, b.limit/2)
			b.limit = min(b.limit, q.maxActive)
			b.successes = 0
			b.failures++
		case status >= 200 && status < 300 && !b.until.After(now):
			b.successes++
			if b.successes >= b.limit {
				b.successes = 0
				b.limit = min(q.maxActive, b.limit+1)
				b.failures = max(0, b.failures-1)
			}
		}
		b.signal()
	})
}

func (p *Permit) FinishHTTP(resp *http.Response) {
	if resp == nil {
		p.Finish(0, "")
		return
	}
	p.Finish(resp.StatusCode, resp.Header.Get("Retry-After"))
}
