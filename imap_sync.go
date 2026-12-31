package mail

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/imap"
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
	conn      *imapLink
	guard     *mailboxGuard
	state     imapState
	hidden    map[string]bool
	observed  uint64
	messages  int
	bytes     int
	remaining int
	partial   bool
	rules     *rulesPass
	snoozes   *snoozePass
}

func newIMAPSync(lib *library, excluded mailbox.Exclusions, exclude string, conn *imapLink, guard *mailboxGuard, examinable int) *imapSync {
	return &imapSync{lib: lib, excluded: excluded, exclude: exclude, conn: conn, guard: guard, remaining: examinable, hidden: make(map[string]bool)}
}

func (p *imapProvider) pass(ctx context.Context, lib *library, _ func()) (bool, error) {
	conn, err := p.connect(ctx)
	if err != nil {
		return false, err
	}
	defer conn.close()
	guard := p.guards.of(p.root)
	writes := &deferredWriter{open: func(ctx context.Context, change mailbox.Change) (labelWriter, func(), error) {
		return p.writer(ctx, lib, change)
	}}
	defer writes.close()
	pass := newIMAPSync(lib, p.exclusions, p.settings.exclude, conn, guard, p.examinable)
	pass.rules = &rulesPass{library: lib, exclusions: p.exclusions, guard: guard, writer: writes, settled: pass.settledIdentities}
	pass.snoozes = &snoozePass{library: lib, guard: guard, clock: p.clock, writer: writes}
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
	failure := s.readFolders(ctx, folders)
	if unsafe {
		failure = errors.Join(failure, ErrIMAPFolderName)
	}
	if failure == nil && !s.partial {
		failure = s.dropAbsent(listed)
	}
	labelsErr := s.writeLabels(folders)
	if stopsPass(ctx, failure) {
		return errors.Join(failure, labelsErr)
	}
	return errors.Join(failure, labelsErr, s.applyRules(ctx))
}

func (s *imapSync) applyRules(ctx context.Context) error {
	rulesErr := s.rules.apply(ctx)
	if stopsRules(ctx, rulesErr) {
		return rulesErr
	}
	return errors.Join(rulesErr, s.snoozes.release(ctx))
}

func (s *imapSync) settledIdentities() (map[string]bool, error) {
	settled := make(map[string]bool)
	err := s.guard.hold(func() error {
		places, err := s.lib.imapPlaces()
		if err != nil {
			return err
		}
		moves, err := s.lib.imapMoves()
		for identity := range places {
			settled[identity] = true
		}
		for _, move := range moves {
			if provisional := imapIdentity(move.Folder, move.Validity, move.UID); provisional != move.Identity {
				delete(settled, provisional)
			}
		}
		return err
	})
	return settled, err
}

func (s *imapSync) applyMoves() error {
	var moves []imapMove
	err := s.guard.hold(func() error {
		read, err := s.lib.imapMoves()
		moves = read
		return err
	})
	if err != nil || len(moves) == 0 {
		return err
	}
	for _, move := range moves {
		if err := s.applyMove(move); err != nil {
			return err
		}
	}
	if err := s.save(); err != nil {
		return err
	}
	return s.guard.hold(func() error { return s.lib.dropIMAPMoves(moves) })
}

func (s *imapSync) applyMove(move imapMove) error {
	folder, found := s.state.Folders[move.Folder]
	if found && folder.Validity != move.Validity {
		return nil
	}
	if found {
		taken, err := s.takenByAnotherMessage(folder, move)
		if err != nil || taken {
			return err
		}
	}
	if !found {
		folder = &imapFolder{Validity: move.Validity}
		s.state.Folders[move.Folder] = folder
	}
	if folder.Known == nil {
		folder.Known = make(map[uint32]string)
	}
	for _, state := range s.state.Folders {
		maps.DeleteFunc(state.Known, func(_ uint32, identity string) bool { return identity == move.Identity })
		state.Retired = slices.DeleteFunc(state.Retired, func(identity string) bool { return identity == move.Identity })
	}
	if previous := folder.Known[move.UID]; previous != "" {
		folder.Retired = append(folder.Retired, previous)
	}
	folder.Known[move.UID] = move.Identity
	folder.Modseq = 0
	return nil
}

func (s *imapSync) takenByAnotherMessage(folder *imapFolder, move imapMove) (bool, error) {
	previous := folder.Known[move.UID]
	if previous == "" || previous == move.Identity {
		return false, nil
	}
	same, err := s.sameMessage(previous, move.Identity)
	return !same, err
}

func (s *imapSync) sameMessage(identity, other string) (bool, error) {
	first, err := s.messageIDOf(identity)
	if err != nil {
		return false, err
	}
	second, err := s.messageIDOf(other)
	if err != nil {
		return false, err
	}
	return first != "" && first == second, nil
}

func (s *imapSync) messageIDOf(identity string) (string, error) {
	message, err := s.lib.Get(identity)
	if _, unreadable := errors.AsType[*unreadableStoredMessageError](err); unreadable || errors.Is(err, ErrNoMessage) {
		return "", nil
	}
	return message.MessageID, err
}

func (s *imapSync) readFolders(ctx context.Context, folders []imap.Folder) error {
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

func checkListing(folders []imap.Folder) error {
	if !slices.ContainsFunc(folders, func(folder imap.Folder) bool { return strings.EqualFold(folder.Name, "INBOX") }) {
		return ErrIMAPListing
	}
	return nil
}

func partitionFolders(listed []imap.Folder) ([]imap.Folder, bool) {
	var safe []imap.Folder
	unsafe := false
	for _, folder := range listed {
		if hasControlName(folder.Name) {
			unsafe = true
			continue
		}
		safe = append(safe, folder)
	}
	return safe, unsafe
}

func (s *imapSync) dropAbsent(listed []imap.Folder) error {
	present := make(map[string]bool, len(listed))
	for _, folder := range listed {
		present[folder.Name] = true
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

func (s *imapSync) writeLabels(folders []imap.Folder) error {
	labels := []mailbox.Label{}
	for _, folder := range folders {
		if _, system := systemLabelID(folder); !system {
			labels = append(labels, mailbox.Label{ID: folderLabelID(folder), Name: folder.DecodedName(), Type: mailbox.UserLabelType})
		}
	}
	return s.lib.WriteJSON(disk.LabelsFile, append(labels, keywordLabels(s.lib)...))
}

func keywordLabels(lib *library) []mailbox.Label {
	seen := make(map[string]bool)
	entries := lib.List()
	for index := range entries {
		for _, labelID := range entries[index].LabelIDs {
			if _, isKeyword := keywordName(labelID); isKeyword {
				seen[labelID] = true
			}
		}
	}
	var labels []mailbox.Label
	for _, labelID := range slices.Sorted(maps.Keys(seen)) {
		name, _ := keywordName(labelID)
		labels = append(labels, mailbox.Label{ID: labelID, Name: name, Type: mailbox.UserLabelType})
	}
	return labels
}

func (s *imapSync) folder(info imap.Folder) error {
	if err := s.applyMoves(); err != nil {
		return err
	}
	state := s.folderState(info.Name)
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

func (s *imapSync) syncFolder(info imap.Folder, state *imapFolder) error {
	selection, err := s.conn.examine(info.Name)
	if err != nil {
		return err
	}
	if state.Validity != selection.Validity {
		state.Retired = append(state.Retired, identitiesOf(state.Known)...)
		state.Known = make(map[uint32]string)
		state.Validity = selection.Validity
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
	return identity == "" || s.hidden[identity] || s.lib.Has(identity)
}

func (s *imapSync) allHeld(state *imapFolder, uids []uint32) bool {
	for _, uid := range uids {
		if !s.held(state, uid) {
			return false
		}
	}
	return true
}

func (s *imapSync) fetchUnknown(info imap.Folder, state *imapFolder, uids []uint32) error {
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

func (s *imapSync) fetchBatch(info imap.Folder, state *imapFolder, batch []uint32) error {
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

func headersByUID(records []imap.Fetch) map[uint32]imap.Fetch {
	byUID := make(map[uint32]imap.Fetch, len(records))
	for _, record := range records {
		if uid, ok := record.UID(); ok {
			byUID[uid] = record
		}
	}
	return byUID
}

func (s *imapSync) fetchOne(info imap.Folder, state *imapFolder, uid uint32, record imap.Fetch) error {
	identity := state.identityOf(info.Name, uid)
	labels := labelsFor(info, record.Flags())
	internal := internalDate(record.InternalDate())
	if !s.excluded.Empty() {
		excluded, err := s.excludedByHeader(uid, identity, record, labels, internal)
		if err != nil {
			return err
		}
		if excluded {
			return s.hide(state, uid, identity)
		}
	}
	body, found, err := s.conn.fetchBody(uid)
	if err != nil || !found {
		return err
	}
	truncated := body.Truncated || record.Size() > int64(len(body.Text))
	header, _ := record.Header()
	message, err := carryRules(buildIMAPMessage(identity, []byte(body.Text), truncated || header.Truncated, labels, internal), s.lib)
	if err != nil {
		return err
	}
	s.messages++
	s.bytes += len(body.Text) + len(header.Text)
	applied, err := s.guard.commit(identity, s.observed, func() error { return s.lib.Put(message) })
	if err != nil || !applied {
		return err
	}
	state.Known[uid] = identity
	return nil
}

func (f *imapFolder) identityOf(name string, uid uint32) string {
	if identity := f.Known[uid]; identity != "" {
		return identity
	}
	return imapIdentity(name, f.Validity, uid)
}

func (s *imapSync) hide(state *imapFolder, uid uint32, identity string) error {
	waiting, err := s.snoozes.waits(identity)
	if err != nil {
		return err
	}
	state.Known[uid] = ""
	if waiting {
		state.Known[uid] = identity
		s.hidden[identity] = true
	}
	return nil
}

func (s *imapSync) excludedByHeader(uid uint32, identity string, record imap.Fetch, labels []string, internal time.Time) (bool, error) {
	header, found := record.Header()
	if !found || header.Truncated || len(header.Text) >= imap.HeaderKeep {
		addresses, present, err := s.conn.fetchAddresses(uid)
		if err != nil {
			return false, err
		}
		if !present || addresses.Truncated {
			return true, nil
		}
		header = addresses
	}
	s.bytes += len(header.Text)
	return s.excluded.ExcludesMessage(headerOnlyMessage(identity, []byte(header.Text), labels, internal)), nil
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

func (s *imapSync) refreshFlags(info imap.Folder, state *imapFolder, selection imap.Selection) error {
	if selection.Modseq != 0 && selection.Modseq == state.Modseq {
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
		state.Modseq = selection.Modseq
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

func (s *imapSync) applyFlags(info imap.Folder, state *imapFolder, record imap.Fetch) (bool, error) {
	uid, ok := record.UID()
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
	labels := labelsFor(info, record.Flags())
	if slices.Equal(labels, message.LabelIDs) {
		return true, nil
	}
	updated := mailbox.WithLabels(message, labels)
	return s.guard.commit(identity, s.observed, func() error { return s.lib.Put(updated) })
}

func incrementalSince(state *imapFolder, selection imap.Selection) uint64 {
	if selection.Modseq <= state.Modseq {
		return 0
	}
	return state.Modseq
}

func (s *imapSync) remove(identity string) (bool, error) {
	return s.guard.commit(identity, s.observed, func() error {
		if err := s.guard.raiseLostReminder(s.lib, identity); err != nil {
			return err
		}
		return s.lib.Remove(identity)
	})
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
