package mail

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type drafting struct {
	box        *account
	guard      *mailboxGuard
	exclusions mailbox.Exclusions
	returns    func(ctx context.Context, identifier string) error
}

func (a *account) drafting() *drafting {
	return &drafting{box: a, guard: a.guards.of(a.root), exclusions: a.exclusions, returns: func(ctx context.Context, identifier string) error { return a.outbox().completeReturn(ctx, identifier) }}
}

func (d *drafting) store() *library {
	return d.box.draftStore()
}

func (e draftEdit) everyone() (bool, error) {
	if !e.all.ok {
		return false, nil
	}
	if e.all.value != allRecipientsValue {
		return false, ErrBadChoice
	}
	if !e.reply.ok {
		return false, ErrAllNeedsReply
	}
	return true, nil
}

func setGiven(target *string, value given) {
	if value.ok {
		*target = value.value
	}
}

func (d *drafting) writeDraft(ctx context.Context, edit draftEdit) (mailbox.Draft, error) {
	identifier, existing := edit.id.value, edit.id.ok && edit.id.value != ""
	if !existing {
		fresh, err := newDraftID()
		if err != nil {
			return mailbox.Draft{}, err
		}
		identifier = fresh
	}
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Draft{}, ErrNoDraft
	}
	if err := d.returns(ctx, identifier); err != nil {
		return mailbox.Draft{}, err
	}
	var result mailbox.Draft
	err := d.guard.mutate([]string{identifier}, func() error {
		store := d.store()
		draft, err := d.draftToWrite(store, identifier, existing)
		if err != nil {
			return err
		}
		store.SweepAttachments(identifier, draft)
		draft, err = d.applyDraftFields(draft, edit)
		if err != nil {
			return err
		}
		if err := store.SaveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func (d *drafting) draftToWrite(store *library, identifier string, existing bool) (mailbox.Draft, error) {
	if !existing {
		return mailbox.NewDraft(identifier, time.Now()), nil
	}
	return d.editableDraft(store, identifier)
}

func (d *drafting) editableDraft(store *library, identifier string) (mailbox.Draft, error) {
	queued, err := store.HasOutgoing(identifier)
	if err != nil || queued {
		return mailbox.Draft{}, errors.Join(err, inOutbox(queued))
	}
	return d.visibleDraft(store, identifier)
}

func (d *drafting) visibleDraft(store *library, identifier string) (mailbox.Draft, error) {
	draft, err := store.Draft(identifier)
	if err != nil {
		return mailbox.Draft{}, err
	}
	if draft.ExcludedBy(d.exclusions) {
		return mailbox.Draft{}, ErrNoDraft
	}
	return draft, nil
}

func (d *drafting) applyDraftFields(draft mailbox.Draft, edit draftEdit) (mailbox.Draft, error) {
	if edit.from.ok && edit.from.value != "" {
		sender, err := d.box.chooseSender(edit.from.value)
		if err != nil {
			return mailbox.Draft{}, err
		}
		draft.From = sender
	}
	setGiven(&draft.To, edit.to)
	setGiven(&draft.Cc, edit.cc)
	setGiven(&draft.Bcc, edit.bcc)
	setGiven(&draft.Subject, edit.subject)
	setGiven(&draft.Body, edit.body)
	everyone, err := edit.everyone()
	if err != nil {
		return mailbox.Draft{}, err
	}
	if edit.reply.ok {
		if err := d.answer(&draft, edit.reply.value, everyone, edit); err != nil {
			return mailbox.Draft{}, err
		}
	}
	if draft.From == "" {
		sender, err := d.box.defaultSender()
		if err != nil {
			return mailbox.Draft{}, err
		}
		draft.From = sender
	}
	if err := validateDraft(draft); err != nil {
		return mailbox.Draft{}, err
	}
	if draft.ExcludedBy(d.exclusions) {
		return mailbox.Draft{}, ErrExcludedAddress
	}
	draft.Updated = time.Now().UTC()
	return draft, nil
}

func (d *drafting) answer(draft *mailbox.Draft, identifier string, everyone bool, edit draftEdit) error {
	message, err := d.box.message(identifier)
	if err != nil {
		return err
	}
	copiesCc := everyone && !edit.cc.ok
	if message.AddressesCut && (!edit.to.ok || copiesCc) {
		return ErrCopyRecipients
	}
	draft.ReplyTo = message.ID
	draft.InReplyTo = mailbox.InReplyTo(message)
	draft.References = mailbox.ReplyReferences(message)
	draft.ThreadID = message.Thread
	if senderErr := d.answerSender(draft, message, edit); senderErr != nil {
		return senderErr
	}
	selves, err := d.box.selfAddresses()
	if err != nil {
		return err
	}
	if !edit.to.ok {
		draft.To = mailbox.ReplyTarget(message, selves)
	}
	if !edit.subject.ok {
		draft.Subject = mailbox.ReplySubject(message.Subject)
	}
	if copiesCc {
		copies, err := mailbox.ReplyCopies(message, draft.To, selves)
		if err != nil {
			return refusalError(err)
		}
		draft.Cc = copies
	}
	return nil
}

func (d *drafting) answerSender(draft *mailbox.Draft, message mailbox.Message, edit draftEdit) error {
	if edit.from.ok {
		return nil
	}
	pick, err := d.box.replySender(message)
	if err != nil || !pick.found {
		return err
	}
	draft.From = pick.from
	return nil
}

func (d *drafting) visibleDrafts() ([]mailbox.Draft, []string, error) {
	store := d.store()
	ids, err := store.DraftIDs()
	if err != nil {
		return nil, nil, err
	}
	var kept []mailbox.Draft
	var unreadable []string
	for _, identifier := range ids {
		draft, err := store.Draft(identifier)
		if errors.Is(err, ErrUnreadableDraft) {
			unreadable = append(unreadable, identifier)
			continue
		}
		if errors.Is(err, ErrNoDraft) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !draft.ExcludedBy(d.exclusions) {
			kept = append(kept, draft)
		}
	}
	slices.SortFunc(kept, func(x, y mailbox.Draft) int {
		return cmp.Or(y.Updated.Compare(x.Updated), strings.Compare(x.ID, y.ID))
	})
	return kept, unreadable, nil
}

func (d *drafting) attachFile(ctx context.Context, identifier, rawName string, asLink bool, source io.Reader) (mailbox.Draft, error) {
	name, err := mailbox.AttachmentName(rawName)
	if err != nil {
		return mailbox.Draft{}, refusalError(err)
	}
	if !mailbox.ValidMessageID(identifier) {
		return mailbox.Draft{}, ErrNoDraft
	}
	store := d.store()
	if returnErr := d.returns(ctx, identifier); returnErr != nil {
		return mailbox.Draft{}, returnErr
	}
	if _, visibleErr := d.editableDraft(store, identifier); visibleErr != nil {
		return mailbox.Draft{}, visibleErr
	}
	staged, err := store.StageAttachment(identifier, source)
	if err != nil {
		return mailbox.Draft{}, err
	}
	var result mailbox.Draft
	err = d.guard.mutate([]string{identifier}, func() error {
		var placeErr error
		result, placeErr = d.placeAttachment(store, identifier, name, asLink, staged)
		return placeErr
	})
	if err != nil {
		return mailbox.Draft{}, errors.Join(err, store.AbandonStaged(identifier, staged))
	}
	return result, nil
}

func (d *drafting) placeAttachment(store *library, identifier, name string, asLink bool, staged disk.StagedAttachment) (mailbox.Draft, error) {
	draft, err := d.editableDraft(store, identifier)
	if err != nil {
		return mailbox.Draft{}, err
	}
	replacing := draft.HasAttachment(name)
	if !replacing && len(draft.Attachments) >= mailbox.MaxDraftAttachments {
		return mailbox.Draft{}, ErrTooManyAttachments
	}
	store.SweepAttachments(identifier, draft)
	file, err := newDraftID()
	if err != nil {
		return mailbox.Draft{}, err
	}
	if err := store.PlaceStaged(identifier, staged, file); err != nil {
		return mailbox.Draft{}, err
	}
	draft.SetAttachment(mailbox.DraftAttachment{Name: name, File: file, Size: staged.Size, Link: asLink})
	draft.Updated = time.Now().UTC()
	if err := store.SaveDraft(draft); err != nil {
		return mailbox.Draft{}, errors.Join(err, store.RemoveAttachment(identifier, file))
	}
	return draft, nil
}

func (d *drafting) detachFile(ctx context.Context, identifier, name string) (mailbox.Draft, error) {
	var result mailbox.Draft
	store := d.store()
	if err := d.returns(ctx, identifier); err != nil {
		return mailbox.Draft{}, err
	}
	err := d.guard.mutate([]string{identifier}, func() error {
		draft, err := d.editableDraft(store, identifier)
		if err != nil {
			return err
		}
		store.SweepAttachments(identifier, draft)
		if !draft.DropAttachment(name) {
			return ErrNoAttachment
		}
		draft.Updated = time.Now().UTC()
		if err := store.SaveDraft(draft); err != nil {
			return err
		}
		result = draft
		return nil
	})
	return result, err
}

func (d *drafting) discardDraft(ctx context.Context, store *library, identifier string) error {
	if !mailbox.ValidMessageID(identifier) {
		return unsent(ErrNoDraft)
	}
	if err := d.returns(ctx, identifier); err != nil {
		return unsent(err)
	}
	return d.guard.mutate([]string{identifier}, func() error {
		if queued, err := store.HasOutgoing(identifier); err != nil || queued {
			return errors.Join(err, inOutbox(queued))
		}
		if _, err := store.Draft(identifier); err != nil && !errors.Is(err, ErrUnreadableDraft) {
			return unsent(err)
		}
		return store.DiscardDraft(identifier)
	})
}

func inOutbox(queued bool) error {
	if queued {
		return ErrInOutbox
	}
	return nil
}
