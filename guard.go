package mail

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const remoteInterval = 5 * time.Minute

type mailboxGuard struct {
	writer         chan struct{}
	passes         chan struct{}
	mu             sync.Mutex
	sequence       uint64
	lastWrite      map[string]uint64
	noticeMu       sync.Mutex
	remoteAt       time.Time
	remoteEvery    time.Duration
	retryAt        map[string]time.Time
	departFailures map[string]time.Time
}

type guardTable struct {
	mu          sync.Mutex
	guards      map[string]*mailboxGuard
	remoteEvery time.Duration
}

func newGuardTable(remoteEvery time.Duration) *guardTable {
	return &guardTable{guards: make(map[string]*mailboxGuard), remoteEvery: remoteEvery}
}

func (t *guardTable) of(root string) *mailboxGuard {
	t.mu.Lock()
	defer t.mu.Unlock()
	guard, found := t.guards[root]
	if !found {
		guard = &mailboxGuard{writer: make(chan struct{}, 1), passes: make(chan struct{}, 1), lastWrite: make(map[string]uint64), remoteEvery: t.remoteEvery, retryAt: make(map[string]time.Time), departFailures: make(map[string]time.Time)}
		t.guards[root] = guard
	}
	return guard
}

func (g *mailboxGuard) deferRetryLocked(identifier string, now time.Time) {
	g.retryAt[identifier] = now.Add(g.remoteEvery)
}

func (g *mailboxGuard) retryWaitsLocked(identifier string, now time.Time) bool {
	retry, waiting := g.retryAt[identifier]
	return waiting && now.Before(retry)
}

func (g *mailboxGuard) now() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sequence
}

func (g *mailboxGuard) hold(read func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return read()
}

func (g *mailboxGuard) mutate(identifiers []string, apply func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.record(identifiers)
	return apply()
}

func (g *mailboxGuard) enterPass(ctx context.Context) (func(), error) {
	select {
	case g.passes <- struct{}{}:
		return func() { <-g.passes }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *mailboxGuard) writeRemote(ctx context.Context, write func() error) error {
	select {
	case g.writer <- struct{}{}:
	case <-ctx.Done():
		return errors.Join(contracts.ErrConnectorUnsent, ctx.Err())
	}
	defer func() { <-g.writer }()
	if err := ctx.Err(); err != nil {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	return write()
}

func (g *mailboxGuard) commit(identifier string, observed uint64, apply func() error) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.changedLocked(identifier, observed) {
		return false, nil
	}
	return true, apply()
}

func (g *mailboxGuard) changedLocked(identifier string, observed uint64) bool {
	return g.lastWrite[identifier] > observed
}

func (g *mailboxGuard) changedSince(identifier string, observed uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.changedLocked(identifier, observed)
}

func (g *mailboxGuard) reportDeparture(err error, now time.Time) error {
	if err == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.departFailures, func(_ string, reported time.Time) bool {
		return now.Sub(reported) >= g.remoteEvery
	})
	message := err.Error()
	if _, reported := g.departFailures[message]; reported {
		return nil
	}
	g.departFailures[message] = now
	return err
}

func (g *mailboxGuard) remoteDue(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.remoteAt) {
		return false
	}
	g.remoteAt = now.Add(g.remoteEvery)
	return true
}

func (g *mailboxGuard) record(identifiers []string) {
	g.sequence++
	for _, identifier := range identifiers {
		g.lastWrite[identifier] = g.sequence
	}
}
