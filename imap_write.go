package mail

import (
	"context"
	"errors"
	"slices"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	imapAttrArchive = `\archive`
	imapFlagDeleted = `\Deleted`
	imapInboxName   = "INBOX"
)

type imapFlagWrite struct {
	flag string
	on   bool
}

type imapPlan struct {
	flags  []imapFlagWrite
	attr   string
	inbox  bool
	moving bool
}

var imapWrittenLabels = []string{mailbox.UnreadLabel, mailbox.StarredLabel, mailbox.InboxLabel, mailbox.TrashLabel, mailbox.SpamLabel}

func planIMAP(change mailbox.Change) (imapPlan, error) {
	if !change.Until.IsZero() {
		return imapPlan{}, ErrIMAPNoSnooze
	}
	for _, label := range slices.Concat(change.Add, change.Remove) {
		if !slices.Contains(imapWrittenLabels, label) {
			return imapPlan{}, ErrIMAPNoLabel
		}
	}
	var plan imapPlan
	plan.flags = flagWrites(change)
	plan.attr, plan.inbox = destinationOf(change)
	plan.moving = plan.attr != "" || plan.inbox
	if !plan.moving && mentionsFolderLabel(change) {
		return imapPlan{}, ErrIMAPNoLabel
	}
	return plan, nil
}

func flagWrites(change mailbox.Change) []imapFlagWrite {
	var writes []imapFlagWrite
	if slices.Contains(change.Add, mailbox.UnreadLabel) {
		writes = append(writes, imapFlagWrite{flag: imap.FlagSeen, on: false})
	}
	if slices.Contains(change.Remove, mailbox.UnreadLabel) {
		writes = append(writes, imapFlagWrite{flag: imap.FlagSeen, on: true})
	}
	if slices.Contains(change.Add, mailbox.StarredLabel) {
		writes = append(writes, imapFlagWrite{flag: imap.FlagFlagged, on: true})
	}
	if slices.Contains(change.Remove, mailbox.StarredLabel) {
		writes = append(writes, imapFlagWrite{flag: imap.FlagFlagged, on: false})
	}
	return writes
}

func destinationOf(change mailbox.Change) (string, bool) {
	switch {
	case slices.Contains(change.Add, mailbox.TrashLabel):
		return imapAttrTrash, false
	case slices.Contains(change.Add, mailbox.SpamLabel):
		return imapAttrJunk, false
	case slices.Contains(change.Add, mailbox.InboxLabel):
		return "", true
	case slices.Contains(change.Remove, mailbox.InboxLabel):
		return imapAttrArchive, false
	}
	return "", false
}

func mentionsFolderLabel(change mailbox.Change) bool {
	for _, label := range []string{mailbox.TrashLabel, mailbox.SpamLabel, mailbox.InboxLabel} {
		if slices.Contains(change.Add, label) || slices.Contains(change.Remove, label) {
			return true
		}
	}
	return false
}

type imapPlace struct {
	folder   string
	uid      uint32
	validity uint32
}

type imapGroup struct {
	folder   string
	validity uint32
	uids     []uint32
}

type imapWriter struct {
	link    *imapLink
	caps    imap.Capabilities
	boxes   []imap.Folder
	state   imapState
	plan    imapPlan
	written bool
}

func (p *imapProvider) writer(ctx context.Context, lib *library, change mailbox.Change) (labelWriter, func(), error) {
	plan, err := planIMAP(change)
	if err != nil {
		return nil, nil, unsent(err)
	}
	link, err := p.connect(ctx)
	if err != nil {
		return nil, nil, unsent(err)
	}
	closer := func() {
		link.logout()
		link.close()
	}
	writer, err := openIMAPWriter(lib, link, plan)
	if err != nil {
		closer()
		return nil, nil, unsent(err)
	}
	return writer, closer, nil
}

func openIMAPWriter(lib *library, link *imapLink, plan imapPlan) (*imapWriter, error) {
	caps, err := link.capabilities()
	if err != nil {
		return nil, err
	}
	boxes, err := link.list()
	if err != nil {
		return nil, err
	}
	state, err := lib.imapState()
	if err != nil {
		return nil, err
	}
	return &imapWriter{link: link, caps: caps, boxes: boxes, state: state, plan: plan}, nil
}

func (w *imapWriter) relabel(_ context.Context, ids []string, change mailbox.Change) error {
	plan, err := planIMAP(change)
	if err != nil {
		return err
	}
	w.plan = plan
	w.written = false
	groups, err := w.groupsOf(ids)
	if err != nil {
		return err
	}
	destination, err := w.destination()
	if err != nil {
		return err
	}
	if err := w.checkAll(groups); err != nil {
		return err
	}
	return w.writeAll(groups, destination)
}

func (w *imapWriter) groupsOf(ids []string) ([]imapGroup, error) {
	places := w.places()
	byFolder := make(map[string]*imapGroup)
	var order []string
	for _, identifier := range ids {
		place, found := places[identifier]
		if !found {
			return nil, ErrNoMessage
		}
		group, known := byFolder[place.folder]
		if !known {
			group = &imapGroup{folder: place.folder, validity: place.validity}
			byFolder[place.folder] = group
			order = append(order, place.folder)
		}
		group.uids = append(group.uids, place.uid)
	}
	groups := make([]imapGroup, 0, len(order))
	for _, folder := range order {
		groups = append(groups, *byFolder[folder])
	}
	return groups, nil
}

func (w *imapWriter) places() map[string]imapPlace {
	places := make(map[string]imapPlace)
	for name, folder := range w.state.Folders {
		for uid, identity := range folder.Known {
			places[identity] = imapPlace{folder: name, uid: uid, validity: folder.Validity}
		}
	}
	return places
}

func (w *imapWriter) destination() (string, error) {
	switch {
	case w.plan.inbox:
		return imapInboxName, nil
	case w.plan.attr == "":
		return "", nil
	}
	for _, box := range w.boxes {
		if slices.Contains(box.Attrs, w.plan.attr) {
			return box.Name, nil
		}
	}
	return "", unsent(&imapMissingFolderError{attr: w.plan.attr})
}

func (w *imapWriter) checkAll(groups []imapGroup) error {
	for _, group := range groups {
		if _, err := w.open(group); err != nil {
			return err
		}
	}
	return nil
}

func (w *imapWriter) open(group imapGroup) (imap.Selection, error) {
	selection, err := w.link.selectWritable(group.folder)
	if err != nil {
		return imap.Selection{}, err
	}
	if !selection.Writable {
		return imap.Selection{}, unsent(ErrIMAPFolderReadOnly)
	}
	if selection.Validity != group.validity {
		return imap.Selection{}, unsent(ErrIMAPValidity)
	}
	for _, write := range w.plan.flags {
		if !selection.Keeps(write.flag) {
			return imap.Selection{}, unsent(ErrIMAPFlagNotKept)
		}
	}
	if w.plan.moving && !w.caps.Move && !w.caps.UIDPlus {
		return imap.Selection{}, unsent(ErrIMAPNoMove)
	}
	if w.plan.moving && !w.caps.Move && !selection.Keeps(imapFlagDeleted) {
		return imap.Selection{}, unsent(ErrIMAPFlagNotKept)
	}
	return selection, nil
}

func (w *imapWriter) writeAll(groups []imapGroup, destination string) error {
	for _, group := range groups {
		if _, err := w.open(group); err != nil {
			return w.settle(err)
		}
		for _, write := range w.plan.flags {
			if err := w.link.setFlag(group.uids, write.flag, write.on); err != nil {
				return w.settle(err)
			}
			w.written = true
		}
		if destination == "" {
			continue
		}
		for _, uid := range group.uids {
			if err := w.relocate(uid, destination); err != nil {
				return w.settle(err)
			}
		}
	}
	return nil
}

func (w *imapWriter) relocate(uid uint32, destination string) error {
	if w.caps.Move {
		if err := w.link.move(uid, destination); err != nil {
			return err
		}
		w.written = true
		return nil
	}
	if err := w.link.copyTo(uid, destination); err != nil {
		return err
	}
	w.written = true
	if err := w.link.setFlag([]uint32{uid}, imapFlagDeleted, true); err != nil {
		return err
	}
	return w.link.expunge(uid)
}

func (w *imapWriter) settle(err error) error {
	if _, unknown := errors.AsType[*unknownOutcomeError](err); unknown {
		return err
	}
	if w.written {
		return &unknownOutcomeError{err: err}
	}
	if errors.Is(err, ErrIMAPRefused) {
		return errors.Join(contracts.ErrConnectorUnsent, err)
	}
	return err
}

func (p *imapProvider) connect(ctx context.Context) (*imapLink, error) {
	if p.secrets == nil {
		return nil, ErrSignInExpired
	}
	secret, err := p.secrets.Secret(ctx, settingPassword)
	if err != nil {
		return nil, err
	}
	link, err := dialIMAP(ctx, p.settings)
	if err != nil {
		return nil, err
	}
	if err := link.login(p.settings.user, secret.Reveal()); err != nil {
		link.close()
		return nil, err
	}
	return link, nil
}
