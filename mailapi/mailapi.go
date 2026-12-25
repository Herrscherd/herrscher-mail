// Package mailapi holds the metadata search types that a mail connector offers its peers.
package mailapi

import (
	"context"
	"errors"
	"time"
)

// MaxMailSearchResults bounds how many mail metadata a search returns.
const MaxMailSearchResults = 50

var (
	// ErrMailSearchWindow reports a search whose window does not end after it starts.
	ErrMailSearchWindow = errors.New("a mail search needs a window that ends after it starts")
	// ErrMailSearchLimit reports a search asking for no result or more than [MaxMailSearchResults].
	ErrMailSearchLimit = errors.New("a mail search asks for between 1 and the maximum number of results")
	// ErrMailSearchSubject reports a search without a normalized subject.
	ErrMailSearchSubject = errors.New("a mail search needs a normalized subject")
	// ErrMailSearchParticipants reports a search naming no participant.
	ErrMailSearchParticipants = errors.New("a mail search names at least one participant")
)

// MailSearchQuery is a search for the metadata of mails exchanged with some participants about a subject within a window.
type MailSearchQuery struct {
	// Participants are email addresses. A mail matches when at least one of them is its sender or one of its recipients.
	Participants []string
	Subject      string
	From         time.Time
	To           time.Time
	Limit        int
}

// Validate reports whether the query can be run.
func (q MailSearchQuery) Validate() error {
	if len(q.Participants) == 0 {
		return ErrMailSearchParticipants
	}
	if q.Subject == "" {
		return ErrMailSearchSubject
	}
	if !q.From.Before(q.To) {
		return ErrMailSearchWindow
	}
	if q.Limit < 1 || q.Limit > MaxMailSearchResults {
		return ErrMailSearchLimit
	}
	return nil
}

// MailMetadata is what a mail search reveals of a mail: its identifier, its subject, its sender, its recipients and its date. It holds no body and no attachment.
type MailMetadata struct {
	ID         string
	Subject    string
	From       string
	Recipients []string
	Date       time.Time
}

// MetadataSearcher answers a [MailSearchQuery] with metadata only. A mail connector offers it to its peers through the peer hook.
type MetadataSearcher interface {
	SearchMailMetadata(ctx context.Context, query MailSearchQuery) ([]MailMetadata, error)
}
