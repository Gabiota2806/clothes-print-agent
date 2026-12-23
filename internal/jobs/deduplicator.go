package jobs

import (
	"sync"
	"time"
)

const defaultTTL = 3 * time.Second

type dedupEntry struct {
	inFlight  bool
	expiresAt time.Time
}

type Deduplicator struct {
	mu      sync.Mutex
	ttl     time.Duration
	clock   func() time.Time
	entries map[string]dedupEntry
}

func NewDeduplicator(ttl time.Duration, clock func() time.Time) *Deduplicator {
	if ttl <= 0 {
		ttl = defaultTTL
	}
	if clock == nil {
		clock = time.Now
	}

	return &Deduplicator{
		ttl:     ttl,
		clock:   clock,
		entries: make(map[string]dedupEntry),
	}
}

func (d *Deduplicator) Acquire(jobID string) (duplicate bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	now := d.clock()
	for id, e := range d.entries {
		if !e.inFlight && !now.Before(e.expiresAt) {
			delete(d.entries, id)
		}
	}

	if e, ok := d.entries[jobID]; ok && (e.inFlight || now.Before(e.expiresAt)) {
		return true
	}

	d.entries[jobID] = dedupEntry{inFlight: true}
	return false
}

func (d *Deduplicator) Complete(jobID string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.entries[jobID] = dedupEntry{
		inFlight:  false,
		expiresAt: d.clock().Add(d.ttl),
	}
}

func (d *Deduplicator) Release(jobID string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	delete(d.entries, jobID)
}
