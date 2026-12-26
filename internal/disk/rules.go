package disk

import (
	"os"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

// RulesFile is the file of the stored rules.
const RulesFile = "rules.json"

// Rules reads the stored rules; an absent file holds none, an unreadable one is reported and kept as it is.
func (s *Store) Rules() ([]mailbox.Rule, error) {
	var stored []mailbox.Rule
	_, err := s.ReadJSON(RulesFile, &stored)
	return stored, err
}

// SaveRules replaces the rules file, and removes it when no rule is stored.
func (s *Store) SaveRules(stored []mailbox.Rule) error {
	if len(stored) == 0 {
		return s.RemoveFile(RulesFile)
	}
	if err := os.MkdirAll(s.root, DirMode); err != nil {
		return err
	}
	return s.WriteJSON(RulesFile, stored)
}
