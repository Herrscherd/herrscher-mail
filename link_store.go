package mail

import (
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func writeLink(lib *library, message mailbox.Message, kind, target string) (bool, error) {
	set, err := lib.Links()
	if err != nil {
		return false, err
	}
	set = storedLinks(lib, set)
	if set.Find(message.ID, kind, target) >= 0 {
		return false, nil
	}
	switch set.Limit(message.ID) {
	case mailbox.LinkMessageFull:
		return false, ErrTooManyLinks
	case mailbox.LinkBoxFull:
		return false, ErrLinksFull
	case mailbox.LinkRoom:
	}
	link := mailbox.Link{Message: message.ID, Type: kind, Target: target, Domains: message.Domains, DomainsCut: message.DomainsCut}
	return true, lib.SaveLinks(append(set, link))
}

func clearLink(lib *library, message mailbox.Message, kind, target string) error {
	set, err := lib.Links()
	if err != nil {
		return err
	}
	set = storedLinks(lib, set)
	index := set.Find(message.ID, kind, target)
	if index < 0 {
		return ErrNoLink
	}
	return lib.SaveLinks(slices.Delete(slices.Clone(set), index, index+1))
}

func storedLinks(lib *library, set mailbox.LinkSet) mailbox.LinkSet {
	return set.Keep(func(link mailbox.Link) bool { return lib.Has(link.Message) })
}

func (a *account) eraseExcludedLinks(lib *library) error {
	set, err := lib.Links()
	if err != nil {
		return err
	}
	kept := set.Keep(func(link mailbox.Link) bool { return !link.ExcludedBy(a.exclusions) })
	if len(kept) == len(set) {
		return nil
	}
	return lib.SaveLinks(kept)
}
