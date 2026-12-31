package mail

import (
	"errors"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const keyTriageUnreadable = "mail.error.triage_unreadable"

// ErrTriageUnreadable reports a decisions file that cannot be read, which is never rebuilt.
var ErrTriageUnreadable = &messageError{text: "the file of decisions cannot be read: it is kept as it is", key: keyTriageUnreadable}

func (l *library) Triage() (mailbox.TriageSet, error) {
	set, err := l.Store.Triage()
	if err != nil {
		return nil, errors.Join(ErrTriageUnreadable, err)
	}
	return set, nil
}

func (a *account) owedReplies(lib *library) ([]mailbox.OwedReply, error) {
	set, err := lib.Triage()
	if err != nil {
		return nil, err
	}
	own, err := a.selfAddresses()
	if err != nil {
		return nil, err
	}
	return set.Owed(a.visibleIn(lib), mailbox.Ownership(own)), nil
}

func storeDecision(lib *library, decision mailbox.Triage) error {
	set, err := lib.Triage()
	if err != nil {
		return err
	}
	return lib.SaveTriage(set.Put(decision).Keep(func(other mailbox.Triage) bool { return lib.Has(other.ID) }))
}

func (a *account) eraseExcludedTriage(lib *library) error {
	set, err := lib.Triage()
	if err != nil {
		return err
	}
	kept := set.Keep(func(decision mailbox.Triage) bool { return !decision.ExcludedBy(a.exclusions) })
	if len(kept) == len(set) {
		return nil
	}
	return lib.SaveTriage(kept)
}
