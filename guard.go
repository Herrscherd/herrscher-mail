package mail

import "sync"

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

func (g *mailboxGuard) mutate(identifiers []string, apply func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sequence++
	for _, identifier := range identifiers {
		g.lastWrite[identifier] = g.sequence
	}
	return apply()
}

func (g *mailboxGuard) commit(identifier string, observed uint64, apply func() error) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lastWrite[identifier] > observed {
		return false, nil
	}
	return true, apply()
}
