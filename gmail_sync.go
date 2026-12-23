package mail

import (
	"context"
	"errors"
	"slices"
)

const requestsPerPass = 500

var errBudgetSpent = errors.New("the request budget of this pass is spent")

type historyKind int

const (
	eventAdded historyKind = iota
	eventDeleted
	eventRelabeled
)

type syncState struct {
	Cursor        string `json:"cursor"`
	HistoryToken  string `json:"history_token"`
	HistoryOffset int    `json:"history_offset"`
	Listing       bool   `json:"listing"`
	Token         string `json:"token"`
	Last          string `json:"last"`
	Seen          int    `json:"seen"`
	Verify        bool   `json:"verify"`
	VerifyAfter   string `json:"verify_after"`
}

type historyEvent struct {
	kind     historyKind
	id       string
	labelIDs []string
}

type gmailSync struct {
	library    *library
	exclusions exclusions
	client     gmailClient
	state      syncState
}

func newGmailSync(lib *library, excluded exclusions, client gmailClient) (*gmailSync, error) {
	var state syncState
	_, err := lib.readJSON(syncFile, &state)
	if errors.Is(err, errCorrupt) {
		state = syncState{}
	} else if err != nil {
		return nil, err
	}
	return &gmailSync{library: lib, exclusions: excluded, client: client, state: state}, nil
}

func (s *gmailSync) run(ctx context.Context) error {
	s.client.budget = &requestBudget{left: requestsPerPass}
	err := s.pass(ctx)
	if errors.Is(err, errBudgetSpent) {
		err = nil
	}
	return errors.Join(err, s.save())
}

func (s *gmailSync) pass(ctx context.Context) error {
	if err := s.refreshLabels(ctx); err != nil {
		return err
	}
	if s.state.Cursor == "" {
		if err := s.restart(ctx); err != nil {
			return err
		}
	}
	if err := s.repairBroken(ctx); err != nil {
		return err
	}
	if err := s.history(ctx); err != nil {
		return err
	}
	if s.state.Listing {
		if err := s.list(ctx); err != nil {
			return err
		}
	}
	if s.state.Listing || !s.state.Verify {
		return nil
	}
	return s.verify(ctx)
}

func (s *gmailSync) save() error {
	return s.library.writeJSON(syncFile, s.state)
}

func (s *gmailSync) refreshLabels(ctx context.Context) error {
	labels, err := s.client.labels(ctx)
	if err != nil {
		return err
	}
	return s.library.writeJSON(labelsFile, labels)
}

func (s *gmailSync) restart(ctx context.Context) error {
	cursor, err := s.client.profile(ctx)
	if err != nil {
		return err
	}
	s.state = syncState{Cursor: cursor, Listing: true, Verify: true}
	return s.save()
}

func (s *gmailSync) repairBroken(ctx context.Context) error {
	for _, identifier := range s.library.brokenIDs() {
		if err := s.fetchNew(ctx, identifier); err != nil {
			return err
		}
	}
	return nil
}

func (s *gmailSync) history(ctx context.Context) error {
	for {
		page, err := s.client.history(ctx, s.state.Cursor, s.state.HistoryToken)
		if isNotFound(err) || (err == nil && page.HistoryID == "") {
			return s.restart(ctx)
		}
		if err != nil {
			return err
		}
		if err := s.applyFrom(ctx, eventsOf(page)); err != nil {
			return err
		}
		if page.NextPageToken == "" {
			s.state.Cursor = page.HistoryID
			s.state.HistoryToken = ""
			s.state.HistoryOffset = 0
			return nil
		}
		s.state.HistoryToken = page.NextPageToken
		s.state.HistoryOffset = 0
	}
}

func (s *gmailSync) applyFrom(ctx context.Context, events []historyEvent) error {
	for s.state.HistoryOffset < len(events) {
		if err := s.applyEvent(ctx, events[s.state.HistoryOffset]); err != nil {
			return err
		}
		s.state.HistoryOffset++
	}
	return nil
}

func eventsOf(page historyPage) []historyEvent {
	var events []historyEvent
	for _, record := range page.History {
		for _, item := range record.MessagesAdded {
			events = append(events, historyEvent{kind: eventAdded, id: item.Message.ID})
		}
		for _, item := range record.MessagesDeleted {
			events = append(events, historyEvent{kind: eventDeleted, id: item.Message.ID})
		}
		for _, item := range append(record.LabelsAdded, record.LabelsRemoved...) {
			events = append(events, historyEvent{kind: eventRelabeled, id: item.Message.ID, labelIDs: item.Message.LabelIDs})
		}
	}
	return events
}

func (s *gmailSync) applyEvent(ctx context.Context, event historyEvent) error {
	switch event.kind {
	case eventDeleted:
		return s.library.remove(event.id)
	case eventRelabeled:
		return s.relabel(ctx, event)
	case eventAdded:
		return s.fetchMissing(ctx, event.id)
	}
	return nil
}

func (s *gmailSync) fetchMissing(ctx context.Context, identifier string) error {
	if s.library.has(identifier) {
		return nil
	}
	return s.fetchNew(ctx, identifier)
}

func (s *gmailSync) relabel(ctx context.Context, event historyEvent) error {
	if !s.library.has(event.id) {
		return nil
	}
	return s.update(ctx, event.id, event.labelIDs)
}

func (s *gmailSync) update(ctx context.Context, identifier string, labelIDs []string) error {
	message, err := s.library.get(identifier)
	switch {
	case errors.Is(err, ErrNoMessage):
		return nil
	case isUnreadableStored(err):
		return s.fetchNew(ctx, identifier)
	case err != nil:
		return err
	}
	return s.library.put(withLabels(message, labelIDs))
}

func (s *gmailSync) list(ctx context.Context) error {
	for s.state.Listing {
		page, err := s.client.messagePage(ctx, s.state.Token)
		if err != nil {
			return err
		}
		identifiers := make([]string, 0, len(page.Messages))
		for _, ref := range page.Messages {
			identifiers = append(identifiers, ref.ID)
		}
		done, err := s.examine(ctx, identifiers)
		if err != nil {
			return err
		}
		if done || page.NextPageToken == "" {
			s.finishListing()
			return nil
		}
		s.state.Token = page.NextPageToken
		s.state.Last = ""
	}
	return nil
}

func (s *gmailSync) examine(ctx context.Context, identifiers []string) (bool, error) {
	for index := resumeAfter(identifiers, s.state.Last); index < len(identifiers); index++ {
		if s.state.Seen >= maxStoredMessages {
			return true, nil
		}
		identifier := identifiers[index]
		if !s.library.has(identifier) {
			if err := s.fetchNew(ctx, identifier); err != nil {
				return false, err
			}
		}
		s.state.Seen++
		s.state.Last = identifier
	}
	return s.state.Seen >= maxStoredMessages, nil
}

func resumeAfter(identifiers []string, last string) int {
	index := slices.Index(identifiers, last)
	if last == "" || index < 0 {
		return 0
	}
	return index + 1
}

func (s *gmailSync) finishListing() {
	s.state.Listing = false
	s.state.Token = ""
	s.state.Last = ""
	s.state.Seen = 0
}

func (s *gmailSync) verify(ctx context.Context) error {
	for _, identifier := range s.library.identifiers() {
		if identifier <= s.state.VerifyAfter {
			continue
		}
		if err := s.verifyOne(ctx, identifier); err != nil {
			return err
		}
		s.state.VerifyAfter = identifier
	}
	s.state.Verify = false
	s.state.VerifyAfter = ""
	return nil
}

func (s *gmailSync) verifyOne(ctx context.Context, identifier string) error {
	minimal, err := s.client.minimal(ctx, identifier)
	if isNotFound(err) {
		return s.library.remove(identifier)
	}
	if err != nil {
		return err
	}
	return s.update(ctx, identifier, minimal.LabelIDs)
}

func (s *gmailSync) fetchNew(ctx context.Context, identifier string) error {
	if !validMessageID(identifier) {
		return nil
	}
	metadata, err := s.client.metadata(ctx, identifier)
	if isNotFound(err) {
		return s.library.remove(identifier)
	}
	if isUnreadableAnswer(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.exclusions.excludes(metadata.addresses()...) {
		return s.library.remove(identifier)
	}
	message, err := s.fullMessage(ctx, metadata)
	if isNotFound(err) {
		return s.library.remove(identifier)
	}
	if err != nil {
		return err
	}
	if s.exclusions.excludesMessage(message) {
		return s.library.remove(identifier)
	}
	return s.library.put(message)
}

func (s *gmailSync) fullMessage(ctx context.Context, metadata rawMessage) (Message, error) {
	full, err := s.client.full(ctx, metadata.ID)
	if isUnreadableAnswer(err) {
		message := newMessage(metadata)
		message.Truncated = true
		return message, nil
	}
	if err != nil {
		return Message{}, err
	}
	return newMessage(full), nil
}

func isUnreadableStored(err error) bool {
	_, found := errors.AsType[*unreadableStoredMessageError](err)
	return found
}

func isUnreadableAnswer(err error) bool {
	return errors.Is(err, ErrResponseTooLarge) || errors.Is(err, errUnreadableAnswer)
}
