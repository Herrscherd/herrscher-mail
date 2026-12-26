package disk

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const outboxDir = "outbox"

// OutgoingIndex lists the waiting messages whose file name is a valid identifier, and the other file names in the outbox.
type OutgoingIndex struct {
	IDs   []string
	Names []string
}

func outgoingFile(identifier string) string {
	return filepath.Join(outboxDir, identifier+".json")
}

// Outgoing reads a waiting message: an absent one is mailbox.ErrAbsent, a corrupt one an *mailbox.UnreadableError, and an invalid identifier opens no file.
func (s *Store) Outgoing(identifier string) (mailbox.Outgoing, error) {
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Outgoing{}, mailbox.ErrAbsent
	}
	var record mailbox.Outgoing
	found, err := s.ReadJSON(outgoingFile(identifier), &record)
	if errors.Is(err, ErrCorrupt) {
		return mailbox.Outgoing{}, &mailbox.UnreadableError{ID: identifier}
	}
	if err != nil {
		return mailbox.Outgoing{}, err
	}
	if !found {
		return mailbox.Outgoing{}, mailbox.ErrAbsent
	}
	return record, nil
}

// HasOutgoing reports whether a message waits under the identifier, whatever its content.
func (s *Store) HasOutgoing(identifier string) (bool, error) {
	if !mailbox.ValidMessageID(identifier) {
		return false, nil
	}
	return s.fileExists(outgoingFile(identifier))
}

// SaveOutgoing replaces the file of a waiting message, and creates the outbox when it is missing.
func (s *Store) SaveOutgoing(record mailbox.Outgoing) error {
	if err := os.MkdirAll(filepath.Join(s.root, outboxDir), dirMode); err != nil {
		return err
	}
	return s.WriteJSON(outgoingFile(record.ID), record)
}

// RemoveOutgoing deletes the file of a waiting message, an absent one is not an error.
func (s *Store) RemoveOutgoing(identifier string) error {
	return s.RemoveFile(outgoingFile(identifier))
}

// OutgoingIDs lists the outbox: an absent outbox holds nothing.
func (s *Store) OutgoingIDs() (OutgoingIndex, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, outboxDir))
	if errors.Is(err, os.ErrNotExist) {
		return OutgoingIndex{}, nil
	}
	if err != nil {
		return OutgoingIndex{}, err
	}
	var index OutgoingIndex
	for _, entry := range entries {
		identifier, isRecord := stripJSON(entry.Name())
		if !isRecord {
			continue
		}
		if mailbox.ValidMessageID(identifier) {
			index.IDs = append(index.IDs, identifier)
		} else {
			index.Names = append(index.Names, entry.Name())
		}
	}
	slices.Sort(index.IDs)
	return index, nil
}
