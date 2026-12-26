package disk

import (
	"os"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const rulesFile = "rules.json"

// Rules reads the stored rules; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Rules() ([]mailbox.Rule, error) {
	var stored []mailbox.Rule
	_, err := s.ReadJSON(rulesFile, &stored)
	return stored, err
}

// SaveRules replaces the rules file, and removes it when no rule is stored.
func (s *Store) SaveRules(stored []mailbox.Rule) error {
	if len(stored) == 0 {
		return s.RemoveFile(rulesFile)
	}
	if err := os.MkdirAll(s.root, DirMode); err != nil {
		return err
	}
	return s.WriteJSON(rulesFile, stored)
}
