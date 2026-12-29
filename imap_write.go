package mail

import (
	"context"
	"errors"
	"slices"
	"strings"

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
	flags []imapFlagWrite
	attr  string
	inbox bool
}

func (p imapPlan) moves(folder string) bool {
	switch {
	case p.inbox:
		return !isIMAPInbox(folder)
	case p.attr == imapAttrArchive:
		return isIMAPInbox(folder)
	}
	return p.attr != ""
}

func isIMAPInbox(folder string) bool {
	return strings.EqualFold(folder, imapInboxName)
}

func isIMAPWrittenLabel(label string) bool {
	switch label {
	case mailbox.UnreadLabel, mailbox.StarredLabel, mailbox.InboxLabel, mailbox.TrashLabel, mailbox.SpamLabel:
		return true
	}
	return false
}

func planIMAP(change mailbox.Change) (imapPlan, error) {
	if !change.Until.IsZero() {
		return imapPlan{}, ErrIMAPNoSnooze
	}
	for _, label := range slices.Concat(change.Add, change.Remove) {
		if !isIMAPWrittenLabel(label) {
			return imapPlan{}, ErrIMAPNoLabel
		}
	}
	var plan imapPlan
	plan.flags = flagWrites(change)
	plan.attr, plan.inbox = destinationOf(change)
	if plan.attr == "" && !plan.inbox && mentionsFolderLabel(change) {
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
	moving   bool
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
	if _, err := planIMAP(change); err != nil {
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
	writer, err := openIMAPWriter(lib, link)
	if err != nil {
		closer()
		return nil, nil, unsent(err)
	}
	return writer, closer, nil
}

func openIMAPWriter(lib *library, link *imapLink) (*imapWriter, error) {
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
	return &imapWriter{link: link, caps: caps, boxes: boxes, state: state}, nil
}

func (w *imapWriter) relabel(_ context.Context, ids []string, change mailbox.Change) error {
	groups, destination, err := w.prepare(ids, change)
	if err != nil {
		return unsent(err)
	}
	return w.writeAll(groups, destination)
}

func (w *imapWriter) prepare(ids []string, change mailbox.Change) ([]imapGroup, string, error) {
	plan, err := planIMAP(change)
	if err != nil {
		return nil, "", err
	}
	w.plan = plan
	w.written = false
	groups, err := w.groupsOf(ids)
	if err != nil {
		return nil, "", err
	}
	groups, destination, err := w.route(groups)
	if err != nil {
		return nil, "", err
	}
	return groups, destination, w.checkAll(groups)
}

func (w *imapWriter) route(groups []imapGroup) ([]imapGroup, string, error) {
	if !slices.ContainsFunc(groups, func(group imapGroup) bool { return w.plan.moves(group.folder) }) {
		return w.concerned(groups, ""), "", nil
	}
	destination, err := w.destination()
	if err != nil {
		return nil, "", err
	}
	return w.concerned(groups, destination), destination, nil
}

func (w *imapWriter) concerned(groups []imapGroup, destination string) []imapGroup {
	var kept []imapGroup
	for _, group := range groups {
		group.moving = w.plan.moves(group.folder) && group.folder != destination
		if group.moving || len(w.plan.flags) > 0 {
			kept = append(kept, group)
		}
	}
	return kept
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
	if w.plan.inbox {
		return imapInboxName, nil
	}
	for _, box := range w.boxes {
		if slices.Contains(box.Attrs, w.plan.attr) {
			return box.Name, nil
		}
	}
	return "", &imapMissingFolderError{attr: w.plan.attr}
}

func (w *imapWriter) checkAll(groups []imapGroup) error {
	for _, group := range groups {
		if err := w.open(group); err != nil {
			return err
		}
	}
	return nil
}

func (w *imapWriter) open(group imapGroup) error {
	selection, err := w.link.selectWritable(group.folder)
	if err != nil {
		return err
	}
	if !selection.Writable {
		return ErrIMAPFolderReadOnly
	}
	if selection.Validity != group.validity {
		return ErrIMAPValidity
	}
	for _, write := range w.plan.flags {
		if !selection.Keeps(write.flag) {
			return ErrIMAPFlagNotKept
		}
	}
	if group.moving && !w.caps.Move && !w.caps.UIDPlus {
		return ErrIMAPNoMove
	}
	if group.moving && !w.caps.Move && !selection.Keeps(imapFlagDeleted) {
		return ErrIMAPFlagNotKept
	}
	return nil
}

func (w *imapWriter) writeAll(groups []imapGroup, destination string) error {
	for _, group := range groups {
		if err := w.open(group); err != nil {
			return w.settle(err)
		}
		for _, write := range w.plan.flags {
			if err := w.link.setFlag(group.uids, write.flag, write.on); err != nil {
				return w.settle(err)
			}
			w.written = true
		}
		if !group.moving {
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
	return unsent(err)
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
