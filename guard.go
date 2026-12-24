package mail

import "sync"

type mailboxGuard struct {
	mu        sync.Mutex
	sequence  uint64
	lastWrite map[string]uint64
}

var mailboxGuards sync.Map

func guardOf(root string) *mailboxGuard {
	guard, _ := mailboxGuards.LoadOrStore(root, &mailboxGuard{lastWrite: make(map[string]uint64)})
	return guard.(*mailboxGuard)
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
