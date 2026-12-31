package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/gmail"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	gmailAPI         = "https://gmail.googleapis.com/gmail/v1/users/me"
	gmailModifyScope = "https://www.googleapis.com/auth/gmail.modify"
	defaultBackoff   = time.Second
)

type remote struct {
	client *gmail.Client
}

func newRemote(base string, client *http.Client, token string, backoff time.Duration) remote {
	return remote{client: gmail.New(base, client, token, backoff)}
}

func (r remote) WithBudget(requests int) remote {
	return remote{client: r.client.WithBudget(requests)}
}

func (r remote) Covers(requests int) bool {
	return r.client.Covers(requests)
}

func (r remote) Labels(ctx context.Context) ([]mailbox.Label, error) {
	labels, err := r.client.Labels(ctx)
	return labels, remoteError(err)
}

func (r remote) Profile(ctx context.Context) (gmail.Profile, error) {
	profile, err := r.client.Profile(ctx)
	return profile, remoteError(err)
}

func (r remote) MessagePage(ctx context.Context, token string) (gmail.IDPage, error) {
	page, err := r.client.MessagePage(ctx, token)
	return page, remoteError(err)
}

func (r remote) History(ctx context.Context, startHistoryID, token string) (gmail.HistoryPage, error) {
	page, err := r.client.History(ctx, startHistoryID, token)
	return page, remoteError(err)
}

func (r remote) Metadata(ctx context.Context, identifier string) (gmail.Metadata, error) {
	metadata, err := r.client.Metadata(ctx, identifier)
	return metadata, remoteError(err)
}

func (r remote) MessageLabels(ctx context.Context, identifier string) ([]string, error) {
	labelIDs, err := r.client.MessageLabels(ctx, identifier)
	return labelIDs, remoteError(err)
}

func (r remote) Full(ctx context.Context, identifier string) (mailbox.Message, error) {
	message, err := r.client.Full(ctx, identifier)
	return message, remoteError(err)
}

func (r remote) BatchModify(ctx context.Context, request gmail.ModifyRequest) error {
	return remoteError(r.client.BatchModify(ctx, request))
}

func (r remote) relabel(ctx context.Context, ids []string, change mailbox.Change) error {
	return r.BatchModify(ctx, gmail.ModifyRequest{IDs: ids, AddLabelIDs: change.Add, RemoveLabelIDs: change.Remove})
}

func (r remote) SendMessage(ctx context.Context, threadID string, raw []byte) error {
	return remoteError(r.client.SendMessage(ctx, threadID, raw))
}

func (r remote) SendAs(ctx context.Context) ([]gmail.SendAs, error) {
	entries, err := r.client.SendAs(ctx)
	return entries, remoteError(err)
}

func (r remote) Attachment(ctx context.Context, identifier, part string, limit int64) (gmail.Content, error) {
	content, err := r.client.Attachment(ctx, identifier, part, limit)
	return content, remoteError(err)
}

func (r remote) SearchIDs(ctx context.Context, criteria string, limit int) ([]string, error) {
	ids, err := r.client.SearchIDs(ctx, criteria, limit)
	return ids, remoteError(err)
}

func remoteError(err error) error {
	if err == nil {
		return nil
	}
	if joined, multiple := err.(interface{ Unwrap() []error }); multiple {
		children := joined.Unwrap()
		translated := make([]error, 0, len(children))
		for _, child := range children {
			translated = append(translated, remoteError(child))
		}
		return errors.Join(translated...)
	}
	if uncertain, found := errors.AsType[gmail.UncertainError](err); found {
		return &unknownOutcomeError{err: remoteError(uncertain.Err)}
	}
	if tooLarge, found := errors.AsType[gmail.TooLargeError](err); found {
		return messageTooLargeError{size: tooLarge.Size, limit: tooLarge.Limit}
	}
	if status, found := errors.AsType[gmail.StatusError](err); found {
		return &apiError{code: status.Code}
	}
	return sentinelError(err)
}

func sentinelError(err error) error {
	switch {
	case errors.Is(err, gmail.ErrSignInExpired):
		return ErrSignInExpired
	case errors.Is(err, gmail.ErrUnreachable):
		return ErrUnreachable
	case errors.Is(err, gmail.ErrResponseTooLarge):
		return ErrResponseTooLarge
	case errors.Is(err, gmail.ErrUnreadableAnswer):
		return errUnreadableAnswer
	}
	return err
}

type unknownOutcomeError struct {
	err error
}

func (e *unknownOutcomeError) Error() string {
	return e.err.Error()
}

func (e *unknownOutcomeError) Unwrap() error {
	return e.err
}

type messageTooLargeError struct {
	size  int
	limit int
}

func (e messageTooLargeError) Error() string {
	return fmt.Sprintf("the message weighs %d bytes, above the %d bytes Gmail accepts", e.size, e.limit)
}

func (e messageTooLargeError) MessageKey() string {
	return keyMessageTooLarge
}

func (e messageTooLargeError) MessageParams() map[string]any {
	return map[string]any{"size": e.size, "limit": e.limit}
}

const keyMessageTooLarge = "mail.error.message_too_large"

func definitelyNotApplied(err error) bool {
	if _, unknown := errors.AsType[*unknownOutcomeError](err); unknown {
		return false
	}
	if errors.Is(err, connector.ErrUnsent) || isBudgetSpent(err) {
		return true
	}
	refusal, refused := errors.AsType[*apiError](err)
	return refused && refusal.code >= http.StatusBadRequest && refusal.code < http.StatusInternalServerError
}

func isServerError(err error) bool {
	status, found := errors.AsType[*apiError](err)
	return found && status.code >= http.StatusInternalServerError
}

func isNotFound(err error) bool {
	status, found := errors.AsType[*apiError](err)
	return found && status.code == http.StatusNotFound
}
