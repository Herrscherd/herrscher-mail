package mail

import (
	"context"
	"errors"
	"fmt"
)

const fetchPerSync = 100

type historyKind int

const (
	eventAdded historyKind = iota
	eventDeleted
	eventRelabeled
)

var errCursorExpired = errors.New("the Gmail history cursor expired")

type syncState struct {
	Cursor   string `json:"cursor"`
	Listing  bool   `json:"listing"`
	Snapshot string `json:"snapshot"`
	Token    string `json:"token"`
	Offset   int    `json:"offset"`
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
	budget     int
}

func newGmailSync(lib *library, excluded exclusions, client gmailClient) (*gmailSync, error) {
	var state syncState
	if _, err := lib.readJSON(syncFile, &state); err != nil {
		return nil, err
	}
	return &gmailSync{library: lib, exclusions: excluded, client: client, state: state}, nil
}

func (s *gmailSync) run(ctx context.Context) error {
	s.budget = fetchPerSync
	labels, err := s.client.labels(ctx)
	if err != nil {
		return err
	}
	if err := s.library.writeJSON(labelsFile, labels); err != nil {
		return err
	}
	if !s.state.Listing && s.state.Cursor != "" {
		err := s.history(ctx)
		if err == nil || !errors.Is(err, errCursorExpired) {
			return err
		}
	}
	if !s.state.Listing {
		if err := s.startListing(ctx); err != nil {
			return err
		}
	}
	_, err = s.list(ctx)
	return err
}

func (s *gmailSync) startListing(ctx context.Context) error {
	snapshot, err := s.client.profile(ctx)
	if err != nil {
		return err
	}
	s.state = syncState{Listing: true, Snapshot: snapshot}
	return s.save()
}

func (s *gmailSync) save() error {
	return s.library.writeJSON(syncFile, s.state)
}

func (s *gmailSync) list(ctx context.Context) (bool, error) {
	for {
		page, err := s.client.messagePage(ctx, s.state.Token)
		if err != nil {
			return false, errors.Join(err, s.save())
		}
		identifiers := make([]string, 0, len(page.Messages))
		for _, ref := range page.Messages {
			identifiers = append(identifiers, ref.ID)
		}
		next, capped, err := s.examine(ctx, identifiers)
		s.state.Offset = next
		if err != nil || capped {
			return false, errors.Join(err, s.save())
		}
		if page.NextPageToken == "" {
			s.state = syncState{Cursor: s.state.Snapshot}
			return true, s.save()
		}
		s.state.Token = page.NextPageToken
		s.state.Offset = 0
		if err := s.save(); err != nil {
			return false, err
		}
	}
}

func (s *gmailSync) examine(ctx context.Context, identifiers []string) (int, bool, error) {
	for index := s.state.Offset; index < len(identifiers); index++ {
		if s.library.has(identifiers[index]) {
			continue
		}
		if s.budget == 0 {
			return index, true, nil
		}
		s.budget--
		if err := s.fetchNew(ctx, identifiers[index]); err != nil {
			return index, false, err
		}
	}
	return len(identifiers), false, nil
}

func (s *gmailSync) history(ctx context.Context) error {
	for {
		page, err := s.client.history(ctx, s.state.Cursor, s.state.Token)
		if isStatus(err, 404) {
			s.state = syncState{}
			return errors.Join(errCursorExpired, s.save())
		}
		if err != nil {
			return errors.Join(err, s.save())
		}
		next, capped, err := s.apply(ctx, eventsOf(page), s.state.Offset)
		s.state.Offset = next
		if err != nil || capped {
			return errors.Join(err, s.save())
		}
		if page.NextPageToken == "" {
			s.state = syncState{Cursor: page.HistoryID}
			return s.save()
		}
		s.state.Token = page.NextPageToken
		s.state.Offset = 0
		if err := s.save(); err != nil {
			return err
		}
	}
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

func (s *gmailSync) apply(ctx context.Context, events []historyEvent, from int) (int, bool, error) {
	for index := from; index < len(events); index++ {
		event := events[index]
		switch event.kind {
		case eventDeleted:
			if err := s.library.remove(event.id); err != nil {
				return index, false, err
			}
		case eventRelabeled:
			if err := s.relabel(event); err != nil {
				return index, false, err
			}
		case eventAdded:
			if s.library.has(event.id) {
				continue
			}
			if s.budget == 0 {
				return index, true, nil
			}
			s.budget--
			if err := s.fetchNew(ctx, event.id); err != nil {
				return index, false, err
			}
		}
	}
	return len(events), false, nil
}

func (s *gmailSync) relabel(event historyEvent) error {
	if !s.library.has(event.id) {
		return nil
	}
	message, err := s.library.get(event.id)
	if err != nil {
		return err
	}
	return s.library.put(withLabels(message, event.labelIDs))
}

func (s *gmailSync) fetchNew(ctx context.Context, identifier string) error {
	metadata, err := s.client.metadata(ctx, identifier)
	if isStatus(err, 404) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.exclusions.excludes(metadata.addresses()...) {
		return nil
	}
	full, err := s.client.full(ctx, identifier)
	if isStatus(err, 404) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("message %s: %w", identifier, err)
	}
	message := newMessage(full)
	if s.exclusions.excludesMessage(message) {
		return nil
	}
	return s.library.put(message)
}
