package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	requestsPerPass       = 500
	requestsPerNewMessage = 2
)

var errBudgetSpent = errors.New("the request budget of this pass is spent")

type historyKind int

const (
	eventAdded historyKind = iota
	eventDeleted
	eventRelabeled
)

type syncState struct {
	Address       string   `json:"address"`
	Cursor        string   `json:"cursor"`
	HistoryToken  string   `json:"history_token"`
	HistoryOffset int      `json:"history_offset"`
	Listing       bool     `json:"listing"`
	Token         string   `json:"token"`
	Last          string   `json:"last"`
	Seen          int      `json:"seen"`
	Verify        bool     `json:"verify"`
	VerifyAfter   string   `json:"verify_after"`
	Retry         []string `json:"retry,omitempty"`
}

type historyEvent struct {
	kind     historyKind
	id       string
	labelIDs []string
	observed uint64
}

type gmailSync struct {
	library    *library
	exclusions mailbox.Exclusions
	client     gmailClient
	state      syncState
	guard      *mailboxGuard
	between    func()
	partial    bool
	clock      func() time.Time
}

func newGmailSync(lib *library, excluded mailbox.Exclusions, client gmailClient, guard *mailboxGuard, clock func() time.Time) (*gmailSync, error) {
	var state syncState
	_, err := lib.ReadJSON(syncFile, &state)
	if errors.Is(err, disk.ErrCorrupt) {
		state = syncState{}
	} else if err != nil {
		return nil, err
	}
	return &gmailSync{library: lib, exclusions: excluded, client: client, state: state, guard: guard, clock: clock}, nil
}

func (s *gmailSync) run(ctx context.Context) error {
	s.client.budget = &requestBudget{left: requestsPerPass}
	passErr := s.pass(ctx)
	s.partial = anyError(passErr, isBudgetSpent)
	err := withoutBudgetSpent(passErr)
	return errors.Join(err, s.save())
}

func withoutBudgetSpent(err error) error {
	if !anyError(err, isBudgetSpent) {
		return err
	}
	if joined, isJoined := err.(interface{ Unwrap() []error }); isJoined {
		var kept []error
		for _, child := range joined.Unwrap() {
			if remaining := withoutBudgetSpent(child); remaining != nil {
				kept = append(kept, remaining)
			}
		}
		return errors.Join(kept...)
	}
	inner := errors.Unwrap(err)
	remaining := withoutBudgetSpent(inner)
	if remaining == nil {
		return nil
	}
	prefix, wrapped := strings.CutSuffix(err.Error(), inner.Error())
	if !wrapped {
		return remaining
	}
	return fmt.Errorf("%s%w", prefix, remaining)
}

func isBudgetSpent(err error) bool {
	return errors.Is(err, errBudgetSpent)
}

func endsPass(err error) bool {
	status, isStatus := errors.AsType[*apiError](err)
	return isBudgetSpent(err) || errors.Is(err, ErrSignInExpired) || (isStatus && status.code == http.StatusTooManyRequests)
}

func stopsPass(ctx context.Context, err error) bool {
	return ctx.Err() != nil || anyError(err, endsPass)
}

func anyError(err error, match func(error) bool) bool {
	if err == nil {
		return false
	}
	if match(err) {
		return true
	}
	if joined, isJoined := err.(interface{ Unwrap() []error }); isJoined {
		for _, child := range joined.Unwrap() {
			if anyError(child, match) {
				return true
			}
		}
		return false
	}
	return anyError(errors.Unwrap(err), match)
}

func (s *gmailSync) pass(ctx context.Context) error {
	aliasesErr := s.refreshAliases(ctx)
	if stopsPass(ctx, aliasesErr) {
		return aliasesErr
	}
	return errors.Join(aliasesErr, s.messages(ctx))
}

func (s *gmailSync) messages(ctx context.Context) error {
	if err := s.refreshLabels(ctx); err != nil {
		return err
	}
	s.departBetween()
	if s.state.Cursor == "" {
		if err := s.restart(ctx); err != nil {
			return err
		}
	}
	if err := s.history(ctx); err != nil {
		return err
	}
	s.departBetween()
	rulesErr := s.applyRules(ctx)
	if stopsPass(ctx, rulesErr) {
		return errors.Join(rulesErr, ctx.Err())
	}
	s.departBetween()
	if s.state.Listing {
		if err := s.list(ctx); err != nil {
			return errors.Join(rulesErr, err)
		}
	}
	s.departBetween()
	if s.state.Verify {
		if err := s.verify(ctx); err != nil {
			return errors.Join(rulesErr, err)
		}
	}
	s.departBetween()
	return errors.Join(s.confirmSnoozes(ctx), s.release(ctx), s.retry(ctx), rulesErr)
}

func (s *gmailSync) departBetween() {
	if s.between != nil {
		s.between()
	}
}

func (s *gmailSync) save() error {
	return s.library.WriteJSON(syncFile, s.state)
}

func (s *gmailSync) refreshLabels(ctx context.Context) error {
	labels, err := s.client.labels(ctx)
	if err != nil {
		return err
	}
	return s.library.WriteJSON(disk.LabelsFile, labels)
}

func (s *gmailSync) restart(ctx context.Context) error {
	current, err := s.client.profile(ctx)
	if err != nil {
		return err
	}
	s.state = syncState{Address: current.EmailAddress, Cursor: current.HistoryID, Listing: true, Verify: true}
	return s.save()
}

func (s *gmailSync) history(ctx context.Context) error {
	for {
		observed := s.guard.now()
		page, err := s.client.history(ctx, s.state.Cursor, s.state.HistoryToken)
		if isNotFound(err) || (err == nil && page.HistoryID == "") {
			return s.restart(ctx)
		}
		if err != nil {
			return err
		}
		if err := s.applyFrom(ctx, eventsOf(page, observed)); err != nil {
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
		s.departBetween()
	}
}

func (s *gmailSync) applyFrom(ctx context.Context, events []historyEvent) error {
	for s.state.HistoryOffset < len(events) {
		err := settled(s.applyEvent(ctx, events[s.state.HistoryOffset]), func() { s.state.HistoryOffset++ })
		if err != nil {
			return err
		}
	}
	return nil
}

func eventsOf(page historyPage, observed uint64) []historyEvent {
	var events []historyEvent
	for _, record := range page.History {
		for _, item := range record.MessagesAdded {
			events = append(events, historyEvent{kind: eventAdded, id: item.Message.ID, observed: observed})
		}
		for _, item := range record.MessagesDeleted {
			events = append(events, historyEvent{kind: eventDeleted, id: item.Message.ID, observed: observed})
		}
		for _, item := range append(record.LabelsAdded, record.LabelsRemoved...) {
			events = append(events, historyEvent{kind: eventRelabeled, id: item.Message.ID, labelIDs: item.Message.LabelIDs, observed: observed})
		}
	}
	return events
}

func (s *gmailSync) applyEvent(ctx context.Context, event historyEvent) error {
	switch event.kind {
	case eventDeleted:
		return s.settleRemote(event.id, event.observed, func() error { return s.library.Remove(event.id) })
	case eventRelabeled:
		return s.relabel(ctx, event)
	case eventAdded:
		return s.fetchMissing(ctx, event.id)
	}
	return nil
}

func (s *gmailSync) fetchMissing(ctx context.Context, identifier string) error {
	if s.library.Has(identifier) {
		return nil
	}
	return s.fetchNew(ctx, identifier)
}

func (s *gmailSync) relabel(ctx context.Context, event historyEvent) error {
	if !s.library.Has(event.id) {
		return nil
	}
	if slices.Contains(event.labelIDs, mailbox.InboxLabel) {
		waiting, err := s.waits(event.id)
		if err != nil {
			return err
		}
		if waiting {
			return s.verifyOne(ctx, event.id)
		}
	}
	return s.update(ctx, event.id, event.labelIDs, event.observed)
}

func (s *gmailSync) update(ctx context.Context, identifier string, labelIDs []string, observed uint64) error {
	_, err := s.library.Get(identifier)
	switch {
	case errors.Is(err, ErrNoMessage):
		return nil
	case isUnreadableStored(err):
		return s.fetchNew(ctx, identifier)
	case err != nil:
		return err
	}
	return s.settleRemote(identifier, observed, func() error {
		message, err := s.library.Get(identifier)
		if err != nil {
			return err
		}
		return s.library.Put(mailbox.WithLabels(message, labelIDs))
	})
}

func (s *gmailSync) settleRemote(identifier string, observed uint64, apply func() error) error {
	return s.applyRemote(identifier, observed, func() error {
		s.forgetRetry(identifier)
		return apply()
	})
}

func (s *gmailSync) applyRemote(identifier string, observed uint64, apply func() error) error {
	applied, err := s.guard.commit(identifier, observed, apply)
	if err == nil && !applied {
		s.deferRetry(identifier)
	}
	return err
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
		s.departBetween()
	}
	return nil
}

func (s *gmailSync) examine(ctx context.Context, identifiers []string) (bool, error) {
	for index := resumeAfter(identifiers, s.state.Last); index < len(identifiers); index++ {
		if s.state.Seen >= maxStoredMessages {
			return true, nil
		}
		identifier := identifiers[index]
		err := settled(s.examineOne(ctx, identifier), func() {
			s.state.Seen++
			s.state.Last = identifier
		})
		if err != nil {
			return false, err
		}
	}
	return s.state.Seen >= maxStoredMessages, nil
}

func (s *gmailSync) examineOne(ctx context.Context, identifier string) error {
	if s.library.Has(identifier) {
		return nil
	}
	return s.fetchNew(ctx, identifier)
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
	for _, identifier := range s.library.Identifiers() {
		if identifier <= s.state.VerifyAfter {
			continue
		}
		err := settled(s.verifyOne(ctx, identifier), func() { s.state.VerifyAfter = identifier })
		if err != nil {
			return err
		}
	}
	s.state.Verify = false
	s.state.VerifyAfter = ""
	return nil
}

func (s *gmailSync) verifyOne(ctx context.Context, identifier string) error {
	observed := s.guard.now()
	minimal, err := s.client.minimal(ctx, identifier)
	switch {
	case isNotFound(err):
		return s.settleRemote(identifier, observed, func() error { return s.library.Remove(identifier) })
	case isUnreadableAnswer(err):
		s.deferRetry(identifier)
		return nil
	case isServerError(err):
		s.deferRetry(identifier)
		return err
	case err != nil:
		return err
	}
	return s.update(ctx, identifier, minimal.LabelIDs, observed)
}

func (s *gmailSync) fetchNew(ctx context.Context, identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return nil
	}
	err := s.fetchMessage(ctx, identifier)
	switch {
	case isUnreadableAnswer(err):
		s.deferRetry(identifier)
		return nil
	case isServerError(err):
		s.deferRetry(identifier)
		return err
	}
	return err
}

func (s *gmailSync) fetchMessage(ctx context.Context, identifier string) error {
	observed := s.guard.now()
	remove := func() error {
		return s.settleRemote(identifier, observed, func() error { return s.library.Remove(identifier) })
	}
	discard := func() error {
		return s.settleRemote(identifier, observed, func() error { return s.library.Discard(identifier) })
	}
	if !s.client.budget.covers(requestsPerNewMessage) {
		return errBudgetSpent
	}
	metadata, err := s.client.metadata(ctx, identifier)
	if isNotFound(err) {
		return remove()
	}
	if err != nil {
		return err
	}
	if s.exclusions.Excludes(metadata.addresses()...) {
		return discard()
	}
	message, err := s.fullMessage(ctx, metadata)
	if isNotFound(err) {
		return remove()
	}
	if err != nil {
		return err
	}
	if s.exclusions.ExcludesMessage(message) {
		return discard()
	}
	return s.settleRemote(identifier, observed, func() error {
		carried, carryErr := carryRules(message, s.library)
		if carryErr != nil {
			return carryErr
		}
		return s.library.Put(carried)
	})
}

func (s *gmailSync) fullMessage(ctx context.Context, metadata rawMessage) (mailbox.Message, error) {
	full, err := s.client.full(ctx, metadata.ID)
	if isUnreadableAnswer(err) {
		message := newMessage(metadata)
		message.Truncated = true
		return message, nil
	}
	if err != nil {
		return mailbox.Message{}, err
	}
	return newMessage(full), nil
}

func (s *gmailSync) retry(ctx context.Context) error {
	for _, identifier := range s.pendingRetries() {
		err := s.retryOne(ctx, identifier)
		if isServerError(err) {
			s.moveToEnd(identifier)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *gmailSync) pendingRetries() []string {
	pending := slices.Clone(s.state.Retry)
	for _, identifier := range s.library.Unreadable() {
		if !slices.Contains(pending, identifier) {
			pending = append(pending, identifier)
		}
	}
	return pending
}

func (s *gmailSync) retryOne(ctx context.Context, identifier string) error {
	if s.library.Has(identifier) {
		return s.verifyOne(ctx, identifier)
	}
	return s.fetchNew(ctx, identifier)
}

func (s *gmailSync) deferRetry(identifier string) {
	if !slices.Contains(s.state.Retry, identifier) {
		s.state.Retry = append(s.state.Retry, identifier)
	}
}

func (s *gmailSync) forgetRetry(identifier string) {
	s.state.Retry = slices.DeleteFunc(s.state.Retry, func(other string) bool { return other == identifier })
}

func (s *gmailSync) moveToEnd(identifier string) {
	s.forgetRetry(identifier)
	s.state.Retry = append(s.state.Retry, identifier)
}

func settled(err error, advance func()) error {
	if err != nil && !isServerError(err) {
		return err
	}
	advance()
	return err
}

func isUnreadableStored(err error) bool {
	_, found := errors.AsType[*unreadableStoredMessageError](err)
	return found
}

func isUnreadableAnswer(err error) bool {
	return errors.Is(err, ErrResponseTooLarge) || errors.Is(err, errUnreadableAnswer)
}
