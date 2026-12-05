package mail

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	storeDirMode     = 0o700
	messagesDir      = "messages"
	labelsFile       = "labels.json"
	maxStoredBytes   = 64 << 10
	maxSnippetBytes  = 512
	maxStoredMessage = 500
)

var (
	// ErrNoStateDir reports a connector given no directory to keep its mail in.
	ErrNoStateDir = errors.New("the mail connector was given no state directory")
	// ErrNoMessage reports a message the mailbox does not hold, or holds behind an excluded domain.
	ErrNoMessage = errors.New("no such message in this mailbox")

	messageID = regexp.MustCompile(`^[0-9a-f]{1,32}$`)
)

// Message is a synced message as the store keeps it, with its headers and a bounded plain text body.
type Message struct {
	ID        string    `json:"id"`
	Thread    string    `json:"thread"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Cc        string    `json:"cc"`
	Subject   string    `json:"subject"`
	Date      time.Time `json:"date"`
	LabelIDs  []string  `json:"label_ids"`
	Snippet   string    `json:"snippet"`
	Body      string    `json:"body"`
	Truncated bool      `json:"truncated"`
}

type store struct {
	root string
}

func (s store) ensure() error {
	return os.MkdirAll(filepath.Join(s.root, messagesDir), storeDirMode)
}

func (s store) saveJSON(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	target := filepath.Join(s.root, name)
	temporary, err := os.CreateTemp(filepath.Dir(target), ".write-*")
	if err != nil {
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		return errors.Join(err, closeAndRemove(temporary))
	}
	if err := temporary.Close(); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	if err := os.Rename(temporary.Name(), target); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return nil
}

func closeAndRemove(file *os.File) error {
	closeErr := file.Close()
	return errors.Join(closeErr, os.Remove(file.Name()))
}

func (s store) loadJSON(name string, into any) error {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	raw, readErr := root.ReadFile(name)
	if err := errors.Join(readErr, root.Close()); err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func (s store) saveMessage(message Message) error {
	if !messageID.MatchString(message.ID) {
		return ErrNoMessage
	}
	return s.saveJSON(filepath.Join(messagesDir, message.ID+".json"), message)
}

func (s store) loadMessage(identifier string) (Message, error) {
	var message Message
	if !messageID.MatchString(identifier) {
		return message, ErrNoMessage
	}
	err := s.loadJSON(filepath.Join(messagesDir, identifier+".json"), &message)
	if errors.Is(err, os.ErrNotExist) {
		return message, ErrNoMessage
	}
	return message, err
}

func (s store) messages() ([]Message, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, messagesDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	messages := make([]Message, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		var message Message
		if err := s.loadJSON(filepath.Join(messagesDir, entry.Name()), &message); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func (s store) remove(identifier string) error {
	err := os.Remove(filepath.Join(s.root, messagesDir, identifier+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s store) keepNewest(limit int) error {
	messages, err := s.messages()
	if err != nil {
		return err
	}
	sort.Slice(messages, func(i, j int) bool { return messages[i].Date.After(messages[j].Date) })
	for index := limit; index < len(messages); index++ {
		if err := s.remove(messages[index].ID); err != nil {
			return err
		}
	}
	return nil
}

func (s store) labels() ([]label, error) {
	var labels []label
	err := s.loadJSON(labelsFile, &labels)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return labels, err
}

func clip(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}
