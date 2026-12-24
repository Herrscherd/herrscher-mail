package mail

import (
	"slices"
	"sync"
)

type mailboxGuard struct {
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
		guard = &mailboxGuard{lastWrite: make(map[string]uint64)}
		t.guards[root] = guard
	}
	return guard
}

func (g *mailboxGuard) now() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sequence
}

func (g *mailboxGuard) begin() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.lastWrite)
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

func (g *mailboxGuard) settle(identifiers []string, observed uint64, apply func(kept []string) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := slices.DeleteFunc(slices.Clone(identifiers), func(identifier string) bool {
		return g.lastWrite[identifier] > observed
	})
	if len(kept) == 0 {
		return nil
	}
	g.record(kept)
	return apply(kept)
}

func (g *mailboxGuard) commit(identifier string, observed uint64, apply func() error) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lastWrite[identifier] > observed {
		return false, nil
	}
	return true, apply()
}

func (g *mailboxGuard) record(identifiers []string) {
	g.sequence++
	for _, identifier := range identifiers {
		g.lastWrite[identifier] = g.sequence
	}
}
