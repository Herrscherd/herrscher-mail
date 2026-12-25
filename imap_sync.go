package mail

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	imapStateFile    = "imap.json"
	imapPassMessages = 200
	imapPassBytes    = 16 << 20
	imapFetchBatch   = 50
	imapDateLayout   = "_2-Jan-2006 15:04:05 -0700"
)

type imapState struct {
	Exclude string                 `json:"exclude"`
	Folders map[string]*imapFolder `json:"folders"`
}

type imapFolder struct {
	Validity uint32            `json:"validity"`
	Modseq   uint64            `json:"modseq"`
	Known    map[uint32]string `json:"known"`
	Retired  []string          `json:"retired,omitempty"`
}

type imapSync struct {
	lib      *library
	excluded exclusions
	exclude  string
	conn     *imapConn
	guard    *mailboxGuard
	state    imapState
	observed uint64
	messages int
	bytes    int
}

func newIMAPSync(lib *library, excluded exclusions, exclude string, conn *imapConn, guard *mailboxGuard) *imapSync {
	return &imapSync{lib: lib, excluded: excluded, exclude: exclude, conn: conn, guard: guard}
}

func (a *account) imapPass(ctx context.Context, lib *library) error {
	if a.secrets == nil {
		return ErrSignInExpired
	}
	secret, err := a.secrets.Secret(ctx, settingPassword)
	if err != nil {
		return err
	}
	conn, err := dialIMAP(ctx, *a.imap)
	if err != nil {
		return err
	}
	defer conn.close()
	if err := conn.login(a.imap.user, secret.Reveal()); err != nil {
		return err
	}
	return newIMAPSync(lib, a.exclusions, a.imap.exclude, conn, a.guards.of(a.root)).run(ctx)
}

func (s *imapSync) run(ctx context.Context) error {
	if err := s.loadState(); err != nil {
		return err
	}
	s.observed = s.guard.now()
	folders, err := s.conn.list()
	if err != nil {
		return err
	}
	sortFolders(folders)
	if err := s.writeLabels(folders); err != nil {
		return err
	}
	for _, folder := range folders {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.spent() {
			return nil
		}
		if err := s.folder(folder); err != nil {
			return err
		}
	}
	return nil
}

func (s *imapSync) loadState() error {
	var state imapState
	found, err := s.lib.readJSON(imapStateFile, &state)
	if errors.Is(err, errCorrupt) {
		return ErrIMAPState
	}
	if err != nil {
		return err
	}
	if !found {
		state = imapState{}
	}
	if state.Folders == nil {
		state.Folders = make(map[string]*imapFolder)
	}
	if state.Exclude != s.exclude {
		for _, folder := range state.Folders {
			dropExcluded(folder)
		}
		state.Exclude = s.exclude
	}
	s.state = state
	return nil
}

func dropExcluded(folder *imapFolder) {
	for uid, identity := range folder.Known {
		if identity == "" {
			delete(folder.Known, uid)
		}
	}
}

func (s *imapSync) save() error {
	return s.lib.writeJSON(imapStateFile, s.state)
}

func (s *imapSync) spent() bool {
	return s.messages >= imapPassMessages || s.bytes >= imapPassBytes
}

func (s *imapSync) writeLabels(folders []imapFolderInfo) error {
	labels := []Label{}
	for _, folder := range folders {
		if folderLabelID(folder) == folder.name {
			labels = append(labels, Label{ID: folder.name, Name: decodeMailboxName(folder.name), Type: "user"})
		}
	}
	return s.lib.writeJSON(labelsFile, labels)
}

func (s *imapSync) folder(info imapFolderInfo) error {
	state := s.folderState(info.name)
	err := s.syncFolder(info, state)
	return errors.Join(err, s.save())
}

func (s *imapSync) folderState(name string) *imapFolder {
	state, found := s.state.Folders[name]
	if !found {
		state = &imapFolder{}
		s.state.Folders[name] = state
	}
	if state.Known == nil {
		state.Known = make(map[uint32]string)
	}
	return state
}

func (s *imapSync) syncFolder(info imapFolderInfo, state *imapFolder) error {
	selection, err := s.conn.examine(info.name)
	if err != nil {
		return err
	}
	if state.Validity != selection.validity {
		state.Retired = append(state.Retired, identitiesOf(state.Known)...)
		state.Known = make(map[uint32]string)
		state.Validity = selection.validity
		state.Modseq = 0
	}
	uids, err := s.conn.searchAll()
	if err != nil {
		return err
	}
	if err := s.dropVanished(state, uids); err != nil {
		return err
	}
	if err := s.fetchUnknown(info, state, uids); err != nil {
		return err
	}
	if !allKnown(state, uids) {
		return nil
	}
	if err := s.purgeRetired(state); err != nil {
		return err
	}
	if s.spent() {
		return nil
	}
	return s.refreshFlags(info, state, selection)
}

func (s *imapSync) dropVanished(state *imapFolder, uids []uint32) error {
	listed := make(map[uint32]bool, len(uids))
	for _, uid := range uids {
		listed[uid] = true
	}
	var result error
	for uid, identity := range state.Known {
		if listed[uid] {
			continue
		}
		if identity != "" {
			result = errors.Join(result, s.settle(identity, s.lib.remove))
		}
		delete(state.Known, uid)
	}
	return result
}

func (s *imapSync) fetchUnknown(info imapFolderInfo, state *imapFolder, uids []uint32) error {
	pending := unknownUIDs(state, uids)
	for start := 0; start < len(pending); start += imapFetchBatch {
		batch := pending[start:min(start+imapFetchBatch, len(pending))]
		if err := s.fetchBatch(info, state, batch); err != nil || s.spent() {
			return err
		}
	}
	return nil
}

func (s *imapSync) fetchBatch(info imapFolderInfo, state *imapFolder, batch []uint32) error {
	records, err := s.conn.fetchHeaders(batch)
	if err != nil {
		return err
	}
	byUID := headersByUID(records)
	for _, uid := range batch {
		record, found := byUID[uid]
		if !found {
			continue
		}
		if s.spent() {
			return nil
		}
		if fetchErr := s.fetchOne(info, state, uid, record); fetchErr != nil {
			return fetchErr
		}
	}
	return nil
}

func headersByUID(records []imapFetch) map[uint32]imapFetch {
	byUID := make(map[uint32]imapFetch, len(records))
	for _, record := range records {
		if uid, ok := record.uid(); ok {
			byUID[uid] = record
		}
	}
	return byUID
}

func (s *imapSync) fetchOne(info imapFolderInfo, state *imapFolder, uid uint32, record imapFetch) error {
	identity := imapIdentity(info.name, state.Validity, uid)
	labels := labelsFor(info, record.flags())
	header := record.fields["BODY[HEADER]"]
	internal := internalDate(record.internalDate())
	if s.excluded.excludesMessage(headerOnlyMessage(identity, []byte(header.text), labels, internal)) {
		state.Known[uid] = ""
		s.bytes += len(header.text)
		return nil
	}
	body, err := s.conn.fetchBody(uid)
	if err != nil {
		return err
	}
	truncated := body.truncated || record.size() > int64(len(body.text))
	message := buildIMAPMessage(identity, []byte(body.text), truncated || header.truncated, labels, internal)
	s.messages++
	s.bytes += len(body.text) + len(header.text)
	applied, err := s.guard.commit(identity, s.observed, func() error { return s.lib.put(message) })
	if err != nil || !applied {
		return err
	}
	state.Known[uid] = identity
	return nil
}

func (s *imapSync) purgeRetired(state *imapFolder) error {
	var result error
	for _, identity := range state.Retired {
		result = errors.Join(result, s.settle(identity, s.lib.remove))
	}
	if result != nil {
		return result
	}
	state.Retired = nil
	return nil
}

func (s *imapSync) refreshFlags(info imapFolderInfo, state *imapFolder, selection imapSelection) error {
	if selection.modseq != 0 && selection.modseq == state.Modseq {
		return nil
	}
	records, err := s.conn.fetchFlags(selection.modseq != 0, state.Modseq)
	if err != nil {
		return err
	}
	for _, record := range records {
		uid, ok := record.uid()
		identity := state.Known[uid]
		if !ok || identity == "" {
			continue
		}
		message, err := s.lib.get(identity)
		if err != nil {
			continue
		}
		labels := labelsFor(info, record.flags())
		if slices.Equal(labels, message.LabelIDs) {
			continue
		}
		updated := withLabels(message, labels)
		if err := s.settle(identity, func(string) error { return s.lib.put(updated) }); err != nil {
			return err
		}
	}
	state.Modseq = selection.modseq
	return nil
}

func (s *imapSync) settle(identity string, apply func(string) error) error {
	_, err := s.guard.commit(identity, s.observed, func() error { return apply(identity) })
	return err
}

func allKnown(state *imapFolder, uids []uint32) bool {
	for _, uid := range uids {
		if _, known := state.Known[uid]; !known {
			return false
		}
	}
	return true
}

func unknownUIDs(state *imapFolder, uids []uint32) []uint32 {
	var pending []uint32
	for _, uid := range uids {
		if _, known := state.Known[uid]; !known {
			pending = append(pending, uid)
		}
	}
	slices.Sort(pending)
	return pending
}

func identitiesOf(known map[uint32]string) []string {
	var identities []string
	for _, identity := range known {
		if identity != "" {
			identities = append(identities, identity)
		}
	}
	return identities
}

func imapIdentity(folder string, validity, uid uint32) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d", folder, validity, uid)))
	return "i" + hex.EncodeToString(sum[:16])
}

func labelsFor(info imapFolderInfo, flags []string) []string {
	labels := []string{folderLabelID(info)}
	if !slices.Contains(flags, imapFlagSeen) {
		labels = append(labels, gmailUnread)
	}
	if slices.Contains(flags, imapFlagFlagged) {
		labels = append(labels, gmailStarred)
	}
	return labels
}

func folderLabelID(info imapFolderInfo) string {
	switch {
	case strings.EqualFold(info.name, "INBOX"):
		return gmailInbox
	case slices.Contains(info.attrs, imapAttrSent):
		return gmailSent
	case slices.Contains(info.attrs, imapAttrDrafts):
		return gmailDraft
	case slices.Contains(info.attrs, imapAttrTrash):
		return gmailTrash
	case slices.Contains(info.attrs, imapAttrJunk):
		return gmailSpam
	}
	return info.name
}

func sortFolders(folders []imapFolderInfo) {
	rank := func(folder imapFolderInfo) int {
		if strings.EqualFold(folder.name, "INBOX") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(folders, func(a, b imapFolderInfo) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.name, b.name))
	})
}

func internalDate(text string) time.Time {
	parsed, err := time.Parse(imapDateLayout, text)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}
