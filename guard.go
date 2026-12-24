package mail

import (
	"context"
	"errors"
	"sync"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

type mailboxGuard struct {
	writer    chan struct{}
	mu        sync.Mutex
	sequence  uint64
	lastWrite map[string]uint64
}

type guardTable struct {
	mu     sync.Mutex
	guards map[string]*mailboxGuard
}

func newGuardTable() *guardTable {
	return &guardTable{guards: make(map[string]*mailboxGuard)}
}

func (t *guardTable) of(root string) *mailboxGuard {
	t.mu.Lock()
	defer t.mu.Unlock()
	guard, found := t.guards[root]
	if !found {
		guard = &mailboxGuard{writer: make(chan struct{}, 1), lastWrite: make(map[string]uint64)}
		t.guards[root] = guard
	}
	return guard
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

func (g *mailboxGuard) record(identifiers []string) {
	g.sequence++
	for _, identifier := range identifiers {
		g.lastWrite[identifier] = g.sequence
	}
}
