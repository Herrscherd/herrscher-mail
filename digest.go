package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

const (
	maxThreadMessages     = 15
	bytesPerKiB           = 1 << 10
	threadDataBytes       = 16 << 20
	paramSummary          = "summary"
	paramPoints           = "points"
	keyBadDigest          = "mail.error.bad_digest"
	keyDigestsUnreadable  = "mail.error.digests_unreadable"
	keyDigestCurrent      = "mail.digest.state.current"
	keyDigestStale        = "mail.digest.state.stale"
	keyDigestHead         = "mail.thread.digest"
	keyThreadTruncated    = "mail.thread.truncated"
	keyDigestsEmpty       = "mail.digests.empty"
	keyDigestsTruncated   = "mail.digests.truncated"
	operationThread       = "thread"
	operationDigest       = "digest"
	operationDigestRemove = "digest-remove"
	operationDigests      = "digests"
)

// ErrBadDigest refuses a summary that is empty, too long, or has too many or too long points.
var ErrBadDigest = &messageError{
	text:   fmt.Sprintf("a summary holds text, at most %d points of %d bytes each and %d KiB of text", mailbox.MaxDigestPoints, mailbox.MaxPointBytes, mailbox.MaxDigestBytes/bytesPerKiB),
	key:    keyBadDigest,
	params: map[string]any{"Points": mailbox.MaxDigestPoints, "PointBytes": mailbox.MaxPointBytes, "TextKiB": mailbox.MaxDigestBytes / bytesPerKiB},
}

// ErrDigestsUnreadable reports a summary file that cannot be read, which is never rebuilt.
var ErrDigestsUnreadable = &messageError{text: "the file of summaries cannot be read: it is kept as it is", key: keyDigestsUnreadable}

type digestView struct {
	Text    string    `json:"text"`
	Points  []string  `json:"points"`
	Written time.Time `json:"written"`
	Stale   bool      `json:"stale"`
}

type threadListing struct {
	Thread    string        `json:"thread"`
	Messages  []fullMessage `json:"messages"`
	Truncated bool          `json:"truncated"`
	Total     int           `json:"total"`
	Digest    *digestView   `json:"digest,omitempty"`
}

type digestEntry struct {
	ID      string    `json:"id"`
	Thread  string    `json:"thread"`
	Subject string    `json:"subject"`
	Written time.Time `json:"written"`
	Stale   bool      `json:"stale"`
}

type digestsListing struct {
	Entries   []digestEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
	Total     int           `json:"total"`
}

type digestChange struct {
	ID      string `json:"id"`
	Thread  string `json:"thread"`
	Covered int    `json:"covered"`
}

type digestRemoval struct {
	ID      string `json:"id"`
	Removed bool   `json:"removed"`
}

func (l *library) Digests() (mailbox.DigestSet, error) {
	set, err := l.Store.Digests()
	if err != nil {
		return nil, errors.Join(ErrDigestsUnreadable, err)
	}
	return set, nil
}

func digestViewOf(digest mailbox.Digest, visible map[string]mailbox.Message) *digestView {
	return &digestView{Text: digest.Text, Points: digest.Points, Written: digest.Written, Stale: digest.Stale(visible)}
}

func digestText(view connector.TextView, digest digestView) string {
	state := view.Text(keyDigestCurrent, nil)
	if digest.Stale {
		state = view.Text(keyDigestStale, nil)
	}
	lines := []string{view.Text(keyDigestHead, map[string]any{"State": state, "Written": digest.Written.UTC().Format(time.RFC3339)}), digest.Text}
	for _, point := range digest.Points {
		lines = append(lines, "- "+point)
	}
	return strings.Join(lines, "\n")
}

func threadText(view connector.TextView) (string, error) {
	var listing threadListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	var blocks []string
	if listing.Digest != nil {
		blocks = append(blocks, digestText(view, *listing.Digest))
	}
	for index := range listing.Messages {
		blocks = append(blocks, messageText(view, listing.Messages[index]))
	}
	if listing.Truncated {
		blocks = append(blocks, view.Text(keyThreadTruncated, map[string]any{textShown: len(listing.Messages), textTotal: listing.Total}))
	}
	return strings.Join(blocks, "\n\n"), nil
}

func digestsText(view connector.TextView) (string, error) {
	var listing digestsListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyDigestsEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for index := range listing.Entries {
		lines = append(lines, digestLine(view, listing.Entries[index]))
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyDigestsTruncated, map[string]any{textShown: len(listing.Entries), textTotal: listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func digestLine(view connector.TextView, entry digestEntry) string {
	state := keyDigestCurrent
	if entry.Stale {
		state = keyDigestStale
	}
	return entry.ID + "  " + view.Text(state, nil) + "  " + entry.Written.UTC().Format(time.RFC3339) + "  " + entry.Subject
}
