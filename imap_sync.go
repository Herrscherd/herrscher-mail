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

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	imapStateFile    = "imap.json"
	imapPassMessages = 200
	imapPassBytes    = 16 << 20
	imapFetchBatch   = 50
	imapFlagBatch    = 200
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
	lib       *library
	excluded  mailbox.Exclusions
	exclude   string
	conn      *imapConn
	guard     *mailboxGuard
	state     imapState
	observed  uint64
	messages  int
	bytes     int
	remaining int
	partial   bool
}

func newIMAPSync(lib *library, excluded mailbox.Exclusions, exclude string, conn *imapConn, guard *mailboxGuard, examinable int) *imapSync {
	return &imapSync{lib: lib, excluded: excluded, exclude: exclude, conn: conn, guard: guard, remaining: examinable}
}

func (a *account) imapPass(ctx context.Context, lib *library, settings imapSettings) (bool, error) {
	if a.secrets == nil {
		return false, ErrSignInExpired
	}
	secret, err := a.secrets.Secret(ctx, settingPassword)
	if err != nil {
		return false, err
	}
	conn, err := dialIMAP(ctx, settings)
	if err != nil {
		return false, err
	}
	defer conn.close()
	if err := conn.login(settings.user, secret.Reveal()); err != nil {
		return false, err
	}
	pass := newIMAPSync(lib, a.exclusions, settings.exclude, conn, a.guards.of(a.root), a.examinable)
	if err := pass.run(ctx); err != nil {
		return false, err
	}
	conn.logout()
	return !pass.partial, nil
}

func (s *imapSync) run(ctx context.Context) error {
	if err := s.loadState(); err != nil {
		return err
	}
	s.observed = s.guard.now()
	listed, err := s.conn.list()
	if err != nil {
		return err
	}
	if err := checkListing(listed); err != nil {
		return err
	}
	folders, unsafe := partitionFolders(listed)
	sortFolders(folders)
	if err := s.writeLabels(folders); err != nil {
		return err
	}
	failure := s.readFolders(ctx, folders)
	if unsafe {
		failure = errors.Join(failure, ErrIMAPFolderName)
	}
	if failure != nil || s.partial {
		return failure
	}
	return s.dropAbsent(listed)
}

func (s *imapSync) readFolders(ctx context.Context, folders []imapFolderInfo) error {
	for _, folder := range folders {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.spent() {
			s.partial = true
			return nil
		}
		if err := s.folder(folder); err != nil {
			return err
		}
	}
	return nil
}

func checkListing(folders []imapFolderInfo) error {
	if !slices.ContainsFunc(folders, func(folder imapFolderInfo) bool { return strings.EqualFold(folder.name, "INBOX") }) {
		return ErrIMAPListing
	}
	return nil
}

func partitionFolders(listed []imapFolderInfo) ([]imapFolderInfo, bool) {
	var safe []imapFolderInfo
	unsafe := false
	for _, folder := range listed {
		if hasControlName(folder.name) {
			unsafe = true
			continue
		}
		safe = append(safe, folder)
	}
	return safe, unsafe
}

func (s *imapSync) dropAbsent(listed []imapFolderInfo) error {
	present := make(map[string]bool, len(listed))
	for _, folder := range listed {
		present[folder.name] = true
	}
	var result error
	for name, state := range s.state.Folders {
		if present[name] {
			continue
		}
		complete, err := s.removeFolder(state)
		result = errors.Join(result, err)
		if complete {
			delete(s.state.Folders, name)
		}
	}
	return errors.Join(result, s.save())
}

func (s *imapSync) removeFolder(state *imapFolder) (bool, error) {
	complete := true
	var result error
	for _, identity := range append(identitiesOf(state.Known), state.Retired...) {
		applied, err := s.remove(identity)
		result = errors.Join(result, err)
		complete = complete && applied && err == nil
	}
	return complete, result
}

func (l *library) imapState() (imapState, error) {
	var state imapState
	_, err := l.ReadJSON(imapStateFile, &state)
	if errors.Is(err, disk.ErrCorrupt) {
		return imapState{}, ErrIMAPState
	}
	return state, err
}

func (s *imapSync) loadState() error {
	state, err := s.lib.imapState()
	if err != nil {
		return err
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
	return s.lib.WriteJSON(imapStateFile, s.state)
}

func (s *imapSync) spent() bool {
	return s.messages >= imapPassMessages || s.bytes >= imapPassBytes
}

func (s *imapSync) writeLabels(folders []imapFolderInfo) error {
	labels := []mailbox.Label{}
	for _, folder := range folders {
		if _, system := systemLabelID(folder); !system {
			labels = append(labels, mailbox.Label{ID: folderLabelID(folder), Name: decodeMailboxName(folder.name), Type: mailbox.UserLabelType})
		}
	}
	return s.lib.WriteJSON(disk.LabelsFile, labels)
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
	window := s.window(uids)
	if err := s.fetchUnknown(info, state, window); err != nil {
		return err
	}
	if !s.allHeld(state, window) {
		s.partial = true
	} else if coversFolder(window, uids) {
		if err := s.purgeRetired(state); err != nil {
			return err
		}
	}
	if s.spent() {
		return nil
	}
	return s.refreshFlags(info, state, selection)
}

func (s *imapSync) window(uids []uint32) []uint32 {
	newest := slices.Clone(uids)
	slices.SortFunc(newest, func(a, b uint32) int { return cmp.Compare(b, a) })
	kept := newest[:min(len(newest), s.remaining)]
	s.remaining -= len(kept)
	return kept
}

func coversFolder(window, uids []uint32) bool {
	return len(window) == len(uids)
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
			applied, err := s.remove(identity)
			result = errors.Join(result, err)
			if err != nil || !applied {
				continue
			}
		}
		delete(state.Known, uid)
	}
	return result
}

func (s *imapSync) held(state *imapFolder, uid uint32) bool {
	identity, known := state.Known[uid]
	if !known {
		return false
	}
	return identity == "" || s.lib.Has(identity)
}

func (s *imapSync) allHeld(state *imapFolder, uids []uint32) bool {
	for _, uid := range uids {
		if !s.held(state, uid) {
			return false
		}
	}
	return true
}

func (s *imapSync) fetchUnknown(info imapFolderInfo, state *imapFolder, uids []uint32) error {
	var pending []uint32
	for _, uid := range uids {
		if !s.held(state, uid) {
			pending = append(pending, uid)
		}
	}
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
	internal := internalDate(record.internalDate())
	if !s.excluded.Empty() {
		excluded, err := s.excludedByHeader(uid, identity, record, labels, internal)
		if err != nil {
			return err
		}
		if excluded {
			state.Known[uid] = ""
			return nil
		}
	}
	body, found, err := s.conn.fetchBody(uid)
	if err != nil || !found {
		return err
	}
	truncated := body.truncated || record.size() > int64(len(body.text))
	header := record.fields["BODY[HEADER]"]
	message := buildIMAPMessage(identity, []byte(body.text), truncated || header.truncated, labels, internal)
	s.messages++
	s.bytes += len(body.text) + len(header.text)
	applied, err := s.guard.commit(identity, s.observed, func() error { return s.lib.Put(message) })
	if err != nil || !applied {
		return err
	}
	state.Known[uid] = identity
	return nil
}

func (s *imapSync) excludedByHeader(uid uint32, identity string, record imapFetch, labels []string, internal time.Time) (bool, error) {
	header, found := record.fields["BODY[HEADER]"]
	if !found || header.truncated || len(header.text) >= imapHeaderKeep {
		addresses, present, err := s.conn.fetchAddresses(uid)
		if err != nil {
			return false, err
		}
		if !present || addresses.truncated {
			return true, nil
		}
		header = addresses
	}
	s.bytes += len(header.text)
	return s.excluded.ExcludesMessage(headerOnlyMessage(identity, []byte(header.text), labels, internal)), nil
}

func (s *imapSync) purgeRetired(state *imapFolder) error {
	current := make(map[string]bool, len(state.Known))
	for _, identity := range state.Known {
		current[identity] = true
	}
	var kept []string
	var result error
	for _, identity := range state.Retired {
		if current[identity] {
			continue
		}
		applied, err := s.remove(identity)
		result = errors.Join(result, err)
		if err != nil || !applied {
			kept = append(kept, identity)
		}
	}
	state.Retired = kept
	return result
}

func (s *imapSync) refreshFlags(info imapFolderInfo, state *imapFolder, selection imapSelection) error {
	if selection.modseq != 0 && selection.modseq == state.Modseq {
		return nil
	}
	since := incrementalSince(state, selection)
	uids := knownUIDs(state)
	complete := true
	for start := 0; start < len(uids); start += imapFlagBatch {
		batch := uids[start:min(start+imapFlagBatch, len(uids))]
		records, err := s.conn.fetchFlags(batch, since)
		if err != nil {
			return err
		}
		for _, record := range records {
			applied, err := s.applyFlags(info, state, record)
			if err != nil {
				return err
			}
			complete = complete && applied
		}
	}
	if complete {
		state.Modseq = selection.modseq
	}
	return nil
}

func knownUIDs(state *imapFolder) []uint32 {
	var uids []uint32
	for uid, identity := range state.Known {
		if identity != "" {
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	return uids
}

func (s *imapSync) applyFlags(info imapFolderInfo, state *imapFolder, record imapFetch) (bool, error) {
	uid, ok := record.uid()
	if !ok {
		return true, nil
	}
	identity := state.Known[uid]
	if identity == "" {
		return true, nil
	}
	message, err := s.lib.Get(identity)
	if errors.Is(err, ErrNoMessage) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	labels := labelsFor(info, record.flags())
	if slices.Equal(labels, message.LabelIDs) {
		return true, nil
	}
	updated := mailbox.WithLabels(message, labels)
	return s.guard.commit(identity, s.observed, func() error { return s.lib.Put(updated) })
}

func incrementalSince(state *imapFolder, selection imapSelection) uint64 {
	if selection.modseq <= state.Modseq {
		return 0
	}
	return state.Modseq
}

func (s *imapSync) remove(identity string) (bool, error) {
	return s.guard.commit(identity, s.observed, func() error { return s.lib.Remove(identity) })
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

func internalDate(text string) time.Time {
	parsed, err := time.Parse(imapDateLayout, text)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}
