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
	flags  []imapFlagWrite
	attr   string
	inbox  bool
	snooze bool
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
	for _, label := range slices.Concat(change.Add, change.Remove) {
		if keyword, isKeyword := keywordName(label); isKeyword {
			if !isIMAPAtom(keyword) {
				return imapPlan{}, ErrIMAPKeyword
			}
			continue
		}
		if !isIMAPWrittenLabel(label) {
			return imapPlan{}, ErrIMAPNoLabel
		}
	}
	var plan imapPlan
	plan.flags = flagWrites(change)
	plan.attr, plan.inbox = destinationOf(change)
	plan.snooze = !change.Until.IsZero()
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
	for _, label := range change.Add {
		if keyword, isKeyword := keywordName(label); isKeyword {
			writes = append(writes, imapFlagWrite{flag: keyword, on: true})
		}
	}
	for _, label := range change.Remove {
		if keyword, isKeyword := keywordName(label); isKeyword {
			writes = append(writes, imapFlagWrite{flag: keyword, on: false})
		}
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
	identity string
	folder   string
	uid      uint32
	validity uint32
}

type imapGroupKey struct {
	folder   string
	validity uint32
}

type imapGroup struct {
	folder   string
	validity uint32
	places   []imapPlace
	moving   bool
}

func (g imapGroup) uids() []uint32 {
	uids := make([]uint32, len(g.places))
	for index, place := range g.places {
		uids[index] = place.uid
	}
	return uids
}

type imapWriter struct {
	link      *imapLink
	caps      imap.Capabilities
	boxes     []imap.Folder
	lib       *library
	guard     *mailboxGuard
	plan      imapPlan
	written   bool
	untracked []string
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
	writer, err := openIMAPWriter(lib, p.guards.of(p.root), link)
	if err != nil {
		closer()
		return nil, nil, unsent(err)
	}
	if !change.Until.IsZero() && !writer.caps.UIDPlus {
		closer()
		return nil, nil, unsent(ErrIMAPNoSnooze)
	}
	return writer, closer, nil
}

func openIMAPWriter(lib *library, guard *mailboxGuard, link *imapLink) (*imapWriter, error) {
	caps, err := link.capabilities()
	if err != nil {
		return nil, err
	}
	boxes, err := link.list()
	if err != nil {
		return nil, err
	}
	if _, err := lib.imapState(); err != nil {
		return nil, err
	}
	return &imapWriter{link: link, caps: caps, boxes: boxes, lib: lib, guard: guard}, nil
}

func (w *imapWriter) relabel(_ context.Context, ids []string, change mailbox.Change) error {
	groups, destination, err := w.prepare(ids, change)
	if err != nil {
		return unsent(err)
	}
	err = w.writeAll(groups, destination)
	if len(w.untracked) > 0 {
		return errors.Join(err, &untrackedSnoozeError{identities: slices.Clone(w.untracked)})
	}
	return err
}

func (w *imapWriter) prepare(ids []string, change mailbox.Change) ([]imapGroup, string, error) {
	plan, err := planIMAP(change)
	if err != nil {
		return nil, "", err
	}
	w.plan = plan
	w.written = false
	w.untracked = nil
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
	places, err := w.places()
	if err != nil {
		return nil, err
	}
	byPlace := make(map[imapGroupKey]*imapGroup)
	var order []imapGroupKey
	for _, identifier := range ids {
		place, found := places[identifier]
		if !found {
			return nil, ErrNoMessage
		}
		key := imapGroupKey{folder: place.folder, validity: place.validity}
		group, known := byPlace[key]
		if !known {
			group = &imapGroup{folder: place.folder, validity: place.validity}
			byPlace[key] = group
			order = append(order, key)
		}
		group.places = append(group.places, place)
	}
	groups := make([]imapGroup, 0, len(order))
	for _, key := range order {
		groups = append(groups, *byPlace[key])
	}
	return groups, nil
}

func (w *imapWriter) places() (map[string]imapPlace, error) {
	var places map[string]imapPlace
	err := w.guard.hold(func() error {
		var err error
		places, err = w.lib.imapPlaces()
		return err
	})
	return places, err
}

func (l *library) imapPlaces() (map[string]imapPlace, error) {
	state, err := l.imapState()
	if err != nil {
		return nil, err
	}
	moves, err := l.imapMoves()
	if err != nil {
		return nil, err
	}
	places := make(map[string]imapPlace)
	for name, folder := range state.Folders {
		for uid, identity := range folder.Known {
			places[identity] = imapPlace{identity: identity, folder: name, uid: uid, validity: folder.Validity}
		}
	}
	for _, move := range moves {
		places[move.Identity] = imapPlace{identity: move.Identity, folder: move.Folder, uid: move.UID, validity: move.Validity}
	}
	return places, nil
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
			if err := w.link.setFlag(group.uids(), write.flag, write.on); err != nil {
				return w.settle(err)
			}
			w.written = true
		}
		if !group.moving {
			continue
		}
		for _, place := range group.places {
			if err := w.relocate(place, destination); err != nil {
				return w.settle(err)
			}
		}
	}
	return nil
}

func (w *imapWriter) relocate(place imapPlace, destination string) error {
	if w.caps.Move {
		copied, err := w.link.move(place.uid, destination)
		if err != nil {
			return err
		}
		w.written = true
		return w.carry(place, destination, copied)
	}
	copied, err := w.link.copyTo(place.uid, destination)
	if err != nil {
		return err
	}
	w.written = true
	if err := w.carry(place, destination, copied); err != nil {
		return err
	}
	if err := w.link.setFlag([]uint32{place.uid}, imapFlagDeleted, true); err != nil {
		return err
	}
	return w.link.expunge(place.uid)
}

func (w *imapWriter) carry(place imapPlace, destination string, copied imap.CopyUID) error {
	if !copied.Found {
		if w.plan.snooze {
			w.untracked = append(w.untracked, place.identity)
		}
		return nil
	}
	move := imapMove{Identity: place.identity, Folder: destination, Validity: copied.Validity, UID: copied.UID}
	return w.guard.mutate([]string{place.identity}, func() error { return w.lib.appendIMAPMove(move) })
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
