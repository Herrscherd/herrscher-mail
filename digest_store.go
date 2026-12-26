package mail

import (
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (a *account) writeDigest(lib *library, layout placement, folder, identifier, text string, points []string) (mailbox.Digest, error) {
	if err := a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
		return mailbox.Digest{}, err
	}
	message, err := lib.Get(identifier)
	if err != nil {
		return mailbox.Digest{}, err
	}
	set, err := lib.Digests()
	if err != nil {
		return mailbox.Digest{}, err
	}
	covered, found := mailbox.CoveredBy(a.exclusions.Keep(lib.List()), message.Thread, identifier)
	if !found {
		return mailbox.Digest{}, ErrNoMessage
	}
	digest, err := mailbox.NewDigest(message.Thread, text, points, covered, a.clock())
	if err != nil {
		return mailbox.Digest{}, ErrBadDigest
	}
	kept := set.Put(digest).Keep(func(other mailbox.Digest) bool { return slices.ContainsFunc(other.Covered, lib.Has) })
	return digest, lib.SaveDigests(kept)
}

func (a *account) clearDigest(lib *library, layout placement, folder, identifier string) (bool, error) {
	if err := a.checkMembers(lib, layout, folder, []string{identifier}); err != nil {
		return false, err
	}
	message, err := lib.Get(identifier)
	if err != nil {
		return false, err
	}
	set, err := lib.Digests()
	if err != nil {
		return false, err
	}
	_, had := set.Find(message.Thread)
	return had, lib.SaveDigests(set.Keep(func(digest mailbox.Digest) bool { return digest.Thread != message.Thread }))
}

func (a *account) eraseExcludedDigests(lib *library) error {
	set, err := lib.Digests()
	if err != nil || len(set) == 0 {
		return err
	}
	excluded := make(map[string]bool)
	messages := lib.List()
	for index := range messages {
		if a.exclusions.ExcludesMessage(messages[index]) {
			excluded[messages[index].ID] = true
		}
	}
	kept := set.Keep(func(digest mailbox.Digest) bool {
		return !slices.ContainsFunc(digest.Covered, func(identifier string) bool { return excluded[identifier] })
	})
	if len(kept) == len(set) {
		return nil
	}
	return lib.SaveDigests(kept)
}
