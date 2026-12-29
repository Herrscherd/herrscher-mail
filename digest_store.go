package mail

import (
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func (a *account) writeDigest(lib *library, last mailbox.Message, text string, points []string) (mailbox.Digest, error) {
	set, err := lib.Digests()
	if err != nil {
		return mailbox.Digest{}, err
	}
	covered, found := mailbox.CoveredBy(a.exclusions.Keep(lib.List()), last.Thread, last.ID)
	if !found {
		return mailbox.Digest{}, ErrNoMessage
	}
	digest, err := mailbox.NewDigest(last.Thread, text, points, covered, a.clock())
	if err != nil {
		return mailbox.Digest{}, ErrBadDigest
	}
	kept := set.Put(digest).Keep(func(other mailbox.Digest) bool { return slices.ContainsFunc(other.Covered, lib.Has) })
	return digest, lib.SaveDigests(kept)
}

func clearDigest(lib *library, thread string) (bool, error) {
	set, err := lib.Digests()
	if err != nil {
		return false, err
	}
	if _, found := set.Find(thread); !found {
		return false, nil
	}
	return true, lib.SaveDigests(set.Keep(func(digest mailbox.Digest) bool { return digest.Thread != thread }))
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
