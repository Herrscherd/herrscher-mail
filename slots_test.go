package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-calendar/calendarapi"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"
	"github.com/Herrscherd/herrscher-contracts/i18n"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	testCalendar   = "work"
	testDrive      = "office-drive"
	slotsFrom      = "2026-01-05T09:00:00+01:00"
	slotsTo        = "2026-01-05T19:00:00+01:00"
	dentistStart   = "2026-01-05T15:00:00Z"
	parisAfternoon = "- 2026-01-05 14:00 → 18:00 (Europe/Paris)"
)

type fakeFinder struct {
	answer  calendarapi.FreeSlots
	err     error
	queries []calendarapi.FreeSlotQuery
	during  func()
}

func (f *fakeFinder) FindFreeSlots(_ context.Context, query calendarapi.FreeSlotQuery) (calendarapi.FreeSlots, error) {
	f.queries = append(f.queries, query)
	if f.during != nil {
		f.during()
	}
	return f.answer, f.err
}

type fakePeers struct {
	value any
	err   error
}

func (p fakePeers) Peer(context.Context, contracts.ConnectorName) (any, error) {
	return p.value, p.err
}

type slotFixture struct {
	instance *connector.Instance
	config   connector.Config
}

func slotMailbox(t *testing.T, calendar string, peers connector.PeerResolver) slotFixture {
	t.Helper()
	fake := newFakeGmail()
	fake.add(gmailMessage("m1", "Alice <alice@partner.test>", "Hello", "body", []string{"INBOX"}, syncWhen()))
	conn, config := mailboxConfigWith(t, fake, "bank.example", disk.OSFiles(), time.Now)
	config.Settings.Settings[settingCalendar] = calendar
	config.Peers = peers
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	instance, err := conn.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return slotFixture{instance: instance, config: config}
}

func slotDraft(t *testing.T, fx slotFixture, body string) string {
	t.Helper()
	return createDraft(t, fx.instance, fx.config, map[string]string{
		paramFrom: "me@example.test", paramRecipients: "alice@partner.test", paramSubject: "Hello", paramBody: body,
	}).ID
}

func slotsCall(t *testing.T, fx slotFixture, id string, overrides map[string]string) connector.OperationCall {
	t.Helper()
	values := map[string]string{
		paramID: id, paramWindowFrom: slotsFrom, paramWindowTo: slotsTo, paramMinutes: "30", paramZone: "Europe/Paris",
	}
	maps.Copy(values, overrides)
	return draftCall(t, fx.config, values)
}

func runSlots(t *testing.T, fx slotFixture, call connector.OperationCall) (slotsOutcome, error) {
	t.Helper()
	output, err := fx.instance.Run(context.Background(), operationSlots, call)
	if err != nil {
		return slotsOutcome{}, err
	}
	return decoded[slotsOutcome](t, output.Data), nil
}

func draftOf(t *testing.T, fx slotFixture, id string) mailbox.Draft {
	t.Helper()
	output, err := runDraftOp(t, fx.instance, fx.config, operationDraftRead, map[string]string{paramID: id})
	if err != nil {
		t.Fatal(err)
	}
	return decoded[mailbox.Draft](t, output.Data)
}

func draftBody(t *testing.T, fx slotFixture, id string) string {
	t.Helper()
	return draftOf(t, fx, id).Body
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func periodBetween(t *testing.T, start, end string) calendarapi.Period {
	t.Helper()
	return calendarapi.Period{Start: mustTime(t, start), End: mustTime(t, end)}
}

func oneParisAfternoon(t *testing.T) calendarapi.FreeSlots {
	t.Helper()
	return calendarapi.FreeSlots{Slots: []calendarapi.Period{periodBetween(t, "2026-01-05T13:00:00Z", "2026-01-05T17:00:00Z")}}
}

func slotsView(t *testing.T, outcome slotsOutcome) connector.TextView {
	t.Helper()
	raw, err := json.Marshal(outcome)
	if err != nil {
		t.Fatal(err)
	}
	return connector.TextView{Data: raw, Text: func(key string, _ map[string]any) string { return key }}
}

func TestSlotsAppendsTheFreeSlotsEndToEnd(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "Bonjour\n")
	call := slotsCall(t, fx, id, nil)
	call.Occupations = []connector.Occupation{{Start: mustTime(t, dentistStart), Title: "Dentist", Origin: "agenda"}}
	outcome, err := runSlots(t, fx, call)
	if err != nil {
		t.Fatal(err)
	}
	if len(finder.queries) != 1 {
		t.Fatalf("finder asked %d times, want 1", len(finder.queries))
	}
	query := finder.queries[0]
	if !query.From.Equal(mustTime(t, slotsFrom)) || !query.To.Equal(mustTime(t, slotsTo)) || query.From.Location().String() != "Europe/Paris" {
		t.Errorf("query window = %v to %v in %s", query.From, query.To, query.From.Location())
	}
	if query.Minimum != 30*time.Minute || query.Limit != defaultSlotLimit {
		t.Errorf("query minimum = %v limit = %d", query.Minimum, query.Limit)
	}
	if len(query.Busy) != 1 || !query.Busy[0].Start.Equal(mustTime(t, dentistStart)) || !query.Busy[0].End.Equal(mustTime(t, "2026-01-05T15:01:00Z")) {
		t.Errorf("busy = %+v, want the occupation as one minute", query.Busy)
	}
	if !slices.Equal(outcome.Added, []string{parisAfternoon}) {
		t.Errorf("added = %q", outcome.Added)
	}
	if got, want := draftBody(t, fx, id), "Bonjour\n\n"+parisAfternoon; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestSlotsRefusesAnUndeclaredCalendarBeforeAnySearch(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, "", fakePeers{value: finder})
	id := slotDraft(t, fx, "body")
	_, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
	if !errors.Is(err, ErrCalendarUndeclared) {
		t.Fatalf("err = %v, want ErrCalendarUndeclared", err)
	}
	if len(finder.queries) != 0 {
		t.Errorf("finder asked %d times, want none", len(finder.queries))
	}
	if got := draftBody(t, fx, id); got != "body" {
		t.Errorf("body = %q, want it unchanged", got)
	}
}

func TestSlotsReportsAPeerThatCannotBeUsedWithoutWriting(t *testing.T) {
	tests := []struct {
		name  string
		peers connector.PeerResolver
		want  error
	}{
		{name: "absent", peers: fakePeers{err: connector.ErrPeerAbsent}, want: ErrCalendarAbsent},
		{name: "not offered", peers: fakePeers{err: connector.ErrPeerNotOffered}, want: ErrCalendarNotOffered},
		{name: "without free slots", peers: fakePeers{value: "not a finder"}, want: ErrCalendarNotOffered},
		{name: "not permitted", peers: fakePeers{err: connector.ErrPeerNotPermitted}, want: ErrCalendarNotPermitted},
		{name: "secret missing at the peer", peers: fakePeers{err: connector.ErrSecretMissing}, want: ErrCalendarAccess},
		{name: "cancelled at the peer", peers: fakePeers{err: context.Canceled}, want: context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fx := slotMailbox(t, testCalendar, tc.peers)
			id := slotDraft(t, fx, "body")
			_, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got := draftBody(t, fx, id); got != "body" {
				t.Errorf("body = %q, want it unchanged", got)
			}
		})
	}
}

func TestSlotsReportsAnUnreadableAgendaWithoutWriting(t *testing.T) {
	tests := []struct {
		name   string
		failed error
		want   error
	}{
		{name: "access", failed: calendarapi.ErrFreeSlotAccess, want: ErrCalendarAccess},
		{name: "unavailable", failed: calendarapi.ErrFreeSlotUnavailable, want: ErrCalendarUnavailable},
		{name: "secret missing at the search", failed: connector.ErrSecretMissing, want: ErrCalendarAccess},
		{name: "deadline at the search", failed: context.DeadlineExceeded, want: context.DeadlineExceeded},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finder := &fakeFinder{err: tc.failed}
			fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
			id := slotDraft(t, fx, "body")
			_, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got := draftBody(t, fx, id); got != "body" {
				t.Errorf("body = %q, want it unchanged", got)
			}
		})
	}
}

func TestSlotsRefusesACappedAgendaBeforeSearching(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "body")
	call := slotsCall(t, fx, id, nil)
	call.OccupationsCapped = true
	_, err := runSlots(t, fx, call)
	if !errors.Is(err, ErrOccupationsCapped) {
		t.Fatalf("err = %v, want ErrOccupationsCapped", err)
	}
	if len(finder.queries) != 0 {
		t.Errorf("finder asked %d times, want none", len(finder.queries))
	}
	if got := draftBody(t, fx, id); got != "body" {
		t.Errorf("body = %q, want it unchanged", got)
	}
}

func TestSlotsLinesCrossMidnightWithBothDates(t *testing.T) {
	finder := &fakeFinder{answer: calendarapi.FreeSlots{Slots: []calendarapi.Period{
		periodBetween(t, "2026-01-05T13:00:00Z", "2026-01-05T17:00:00Z"),
		periodBetween(t, "2026-01-05T22:00:00Z", "2026-01-06T00:00:00Z"),
	}}}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "")
	outcome, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{parisAfternoon, "- 2026-01-05 23:00 → 2026-01-06 01:00 (Europe/Paris)"}
	if !slices.Equal(outcome.Added, want) {
		t.Errorf("added = %q, want %q", outcome.Added, want)
	}
	if got := draftBody(t, fx, id); got != strings.Join(want, "\n") {
		t.Errorf("body = %q", got)
	}
}

func TestSlotsFollowTheDaylightSavingChangeInTheZone(t *testing.T) {
	finder := &fakeFinder{answer: calendarapi.FreeSlots{Slots: []calendarapi.Period{
		periodBetween(t, "2026-03-29T00:30:00Z", "2026-03-29T01:30:00Z"),
	}}}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "")
	outcome, err := runSlots(t, fx, slotsCall(t, fx, id, map[string]string{
		paramWindowFrom: "2026-03-29T00:00:00+01:00", paramWindowTo: "2026-03-29T05:00:00+02:00",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := "- 2026-03-29 01:30 → 03:30 (Europe/Paris)"
	if !slices.Equal(outcome.Added, []string{want}) {
		t.Errorf("added = %q, want %q", outcome.Added, want)
	}
}

func TestAWindowWithoutFreeTimeLeavesTheDraftUnchanged(t *testing.T) {
	finder := &fakeFinder{}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "Bonjour\n")
	outcome, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Added) != 0 {
		t.Errorf("added = %q, want none", outcome.Added)
	}
	if got := draftBody(t, fx, id); got != "Bonjour\n" {
		t.Errorf("body = %q, want it unchanged", got)
	}
	text, err := slotsText(slotsView(t, outcome))
	if err != nil {
		t.Fatal(err)
	}
	if text != "mail.slots.none" {
		t.Errorf("text = %q, want the none message", text)
	}
}

func TestSlotsKeepTheExistingBodyByteForByte(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	original := "Ligne un\n  indentée\n\n\n"
	id := slotDraft(t, fx, original)
	if _, err := runSlots(t, fx, slotsCall(t, fx, id, nil)); err != nil {
		t.Fatal(err)
	}
	if got, want := draftBody(t, fx, id), original+parisAfternoon; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestTheAgendaIsReadBeforeTheDraftLock(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "Bonjour\n")
	edit := draftCall(t, fx.config, map[string]string{paramID: id, paramBody: "Bonjour, modifié\n"})
	editDone := make(chan error, 1)
	var editErr error
	editFinished := false
	finder.during = func() {
		go func() {
			_, err := fx.instance.Run(context.Background(), operationDraft, edit)
			editDone <- err
		}()
		select {
		case editErr = <-editDone:
			editFinished = true
		case <-time.After(5 * time.Second):
			t.Error("the draft was locked while its agenda was read")
		}
	}
	if _, err := runSlots(t, fx, slotsCall(t, fx, id, nil)); err != nil {
		t.Fatal(err)
	}
	if !editFinished {
		editErr = <-editDone
	}
	if editErr != nil {
		t.Fatal(editErr)
	}
	if got, want := draftBody(t, fx, id), "Bonjour, modifié\n\n"+parisAfternoon; got != want {
		t.Errorf("body = %q, want the concurrent edit kept: %q", got, want)
	}
}

func TestAPartialSearchIsReportedInTheResponseAndText(t *testing.T) {
	finder := &fakeFinder{answer: calendarapi.FreeSlots{
		Slots:    oneParisAfternoon(t).Slots,
		Partial:  true,
		SyncedAt: mustTime(t, "2026-01-05T08:00:00Z"),
	}}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "")
	outcome, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Partial {
		t.Error("partial = false, want true")
	}
	if outcome.SyncedAt == nil || !outcome.SyncedAt.Equal(mustTime(t, "2026-01-05T08:00:00Z")) {
		t.Errorf("synced_at = %v, want the earlier reading", outcome.SyncedAt)
	}
	text, err := slotsText(slotsView(t, outcome))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mail.slots.partial", "mail.slots.synced"} {
		if !strings.Contains(text, key) {
			t.Errorf("text = %q, want %s", text, key)
		}
	}
}

func TestOccupationTitlesNeverReachTheDraftOrTheReply(t *testing.T) {
	const title = "Confidential board meeting"
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "Bonjour\n")
	call := slotsCall(t, fx, id, nil)
	call.Occupations = []connector.Occupation{{Start: mustTime(t, dentistStart), Title: title, Origin: "agenda"}}
	outcome, err := runSlots(t, fx, call)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(draftBody(t, fx, id), title) {
		t.Error("the occupation title reached the draft body")
	}
	raw, err := json.Marshal(outcome)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), title) {
		t.Errorf("the reply carries the occupation title: %s", raw)
	}
}

func TestSlotsLimitDefaultsToFiveAndIsCapped(t *testing.T) {
	tests := []struct {
		name  string
		limit string
		want  int
	}{
		{name: "default", limit: "", want: defaultSlotLimit},
		{name: "capped", limit: "999", want: calendarapi.MaxFreeSlots},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finder := &fakeFinder{answer: oneParisAfternoon(t)}
			fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
			id := slotDraft(t, fx, "")
			overrides := make(map[string]string)
			if tc.limit != "" {
				overrides[paramLimit] = tc.limit
			}
			if _, err := runSlots(t, fx, slotsCall(t, fx, id, overrides)); err != nil {
				t.Fatal(err)
			}
			if len(finder.queries) != 1 || finder.queries[0].Limit != tc.want {
				t.Errorf("queries = %+v, want limit %d", finder.queries, tc.want)
			}
		})
	}
}

func TestSlotsRefusesBadParametersBeforeSearching(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]string
		param     string
		sentinel  error
	}{
		{name: "window ends before it starts", overrides: map[string]string{paramWindowTo: "2026-01-05T08:00:00+01:00"}, param: paramWindowTo},
		{name: "window longer than the calendar searches", overrides: map[string]string{paramWindowTo: "2026-03-01T10:00:00+01:00"}, sentinel: ErrSlotWindowLong},
		{name: "minutes of zero", overrides: map[string]string{paramMinutes: "0"}, param: paramMinutes},
		{name: "minutes above a day", overrides: map[string]string{paramMinutes: "1441"}, param: paramMinutes},
		{name: "unknown zone", overrides: map[string]string{paramZone: "Mars/Olympus"}, param: paramZone},
		{name: "zone of the server", overrides: map[string]string{paramZone: "Local"}, param: paramZone},
		{name: "limit of zero", overrides: map[string]string{paramLimit: "0"}, param: paramLimit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finder := &fakeFinder{answer: oneParisAfternoon(t)}
			fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
			id := slotDraft(t, fx, "body")
			_, err := runSlots(t, fx, slotsCall(t, fx, id, tc.overrides))
			requireRefusal(t, err, tc.param, tc.sentinel)
			if len(finder.queries) != 0 {
				t.Errorf("finder asked %d times, want none", len(finder.queries))
			}
			if got := draftBody(t, fx, id); got != "body" {
				t.Errorf("body = %q, want it unchanged", got)
			}
		})
	}
}

func queuedID(t *testing.T, fx slotFixture) string {
	t.Helper()
	return queuedDraft(t, fx.instance, fx.config).ID
}

func TestSlotsRefusesAnUnknownOrQueuedDraftBeforeReadingTheAgenda(t *testing.T) {
	tests := []struct {
		name string
		id   func(t *testing.T, fx slotFixture) string
		want error
	}{
		{name: "unknown", id: func(*testing.T, slotFixture) string { return "0123456789abcdef" }, want: ErrNoDraft},
		{name: "queued", id: queuedID, want: ErrInOutbox},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finder := &fakeFinder{answer: oneParisAfternoon(t)}
			fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
			id := tc.id(t, fx)
			_, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(finder.queries) != 0 {
				t.Errorf("finder asked %d times, want none", len(finder.queries))
			}
		})
	}
}

func discardDuringSearch(t *testing.T, fx slotFixture, id string) {
	t.Helper()
	if _, err := runDraftOp(t, fx.instance, fx.config, operationDiscard, map[string]string{paramID: id}); err != nil {
		t.Error(err)
	}
}

func queueDuringSearch(t *testing.T, fx slotFixture, id string) {
	t.Helper()
	values := map[string]string{paramID: id, paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, fx.instance, fx.config, operationSend, values); err != nil {
		t.Error(err)
	}
}

func excludeDuringSearch(t *testing.T, fx slotFixture, id string) {
	t.Helper()
	store := draftStore(instanceRoot(fx.config))
	draft, err := store.Draft(id)
	if err != nil {
		t.Error(err)
		return
	}
	draft.To = "ceo@bank.example"
	if err := store.SaveDraft(draft); err != nil {
		t.Error(err)
	}
}

func TestADraftThatLeavesDuringTheSearchIsNeitherWrittenNorCreatedAgain(t *testing.T) {
	tests := []struct {
		name  string
		leave func(t *testing.T, fx slotFixture, id string)
		want  error
	}{
		{name: "discarded", leave: discardDuringSearch, want: ErrNoDraft},
		{name: "queued", leave: queueDuringSearch, want: ErrInOutbox},
		{name: "excluded", leave: excludeDuringSearch, want: ErrNoDraft},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finder := &fakeFinder{answer: oneParisAfternoon(t)}
			fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
			id := slotDraft(t, fx, "Bonjour\n")
			file := filepath.Join(instanceRoot(fx.config), "drafts", id+".json")
			var left []byte
			finder.during = func() {
				tc.leave(t, fx, id)
				left = fileContent(t, file)
			}
			if _, err := runSlots(t, fx, slotsCall(t, fx, id, nil)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(finder.queries) != 1 {
				t.Fatalf("finder asked %d times, want 1", len(finder.queries))
			}
			if got := fileContent(t, file); !bytes.Equal(got, left) {
				t.Errorf("draft file = %q, want it as it was left: %q", got, left)
			}
		})
	}
}

func fileContent(t *testing.T, file string) []byte {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	return content
}

func TestSlotsRefusesABodyThatWouldOutgrowTheLimitAndKeepsTheDraft(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	body := strings.Repeat("a", mailbox.MaxDraftBody-10)
	id := slotDraft(t, fx, body)
	_, err := runSlots(t, fx, slotsCall(t, fx, id, nil))
	if !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("err = %v, want ErrBodyTooLarge", err)
	}
	if got := draftBody(t, fx, id); got != body {
		t.Errorf("body changed: %d bytes, want the %d bytes kept", len(got), len(body))
	}
}

func TestSlotsKeepTheAttachmentsOfTheDraft(t *testing.T) {
	finder := &fakeFinder{answer: oneParisAfternoon(t)}
	fx := slotMailbox(t, testCalendar, fakePeers{value: finder})
	id := slotDraft(t, fx, "Bonjour\n")
	if _, err := attachTo(t, fx.instance, fx.config, id, "notes.txt", strings.NewReader("notes")); err != nil {
		t.Fatal(err)
	}
	if _, err := runSlots(t, fx, slotsCall(t, fx, id, nil)); err != nil {
		t.Fatal(err)
	}
	draft := draftOf(t, fx, id)
	if len(draft.Attachments) != 1 || draft.Attachments[0].Name != "notes.txt" {
		t.Errorf("attachments = %+v, want notes.txt kept", draft.Attachments)
	}
}

func requireRefusal(t *testing.T, err error, param string, sentinel error) {
	t.Helper()
	if sentinel != nil {
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		return
	}
	var bad badParamError
	if !errors.As(err, &bad) || bad.name != param {
		t.Fatalf("err = %v, want a refusal of the parameter %s", err, param)
	}
}

func peerNames(peers []contracts.ConnectorName) []string {
	names := make([]string, 0, len(peers))
	for _, peer := range peers {
		names = append(names, peer.String())
	}
	return names
}

func TestDeclarePeersNamesOnlyTheConfiguredCalendarAndDrive(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]string
		want     []string
		sentinel error
	}{
		{name: "no setting gives no peer", settings: make(map[string]string)},
		{name: "a setting gives only that peer", settings: map[string]string{settingCalendar: testCalendar}, want: []string{testCalendar}},
		{name: "an invalid setting is refused", settings: map[string]string{settingCalendar: "not a connector"}, sentinel: ErrBadCalendar},
		{name: "a drive setting gives that peer", settings: map[string]string{settingDrive: testDrive}, want: []string{testDrive}},
		{name: "both settings give both peers in order", settings: map[string]string{settingCalendar: testCalendar, settingDrive: testDrive}, want: []string{testCalendar, testDrive}},
		{name: "an invalid drive setting is refused", settings: map[string]string{settingDrive: "not a connector"}, sentinel: ErrBadDrive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			peers, err := declaredPeers(contracts.PluginConfig{Settings: tc.settings})
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("err = %v, want %v", err, tc.sentinel)
			}
			if got := peerNames(peers); !slices.Equal(got, tc.want) {
				t.Errorf("peers = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTheSlotBoundsInTheTextsMatchTheCode(t *testing.T) {
	catalog, err := i18n.NewCatalog(nil, localeRoot{})
	if err != nil {
		t.Fatal(err)
	}
	digits := regexp.MustCompile(`\d+`)
	tests := []struct {
		key    string
		params map[string]any
		want   []string
	}{
		{key: "mail.param.minutes", want: []string{"1", strconv.Itoa(maxSlotMinutes)}},
		{key: "mail.param.slot_limit", want: []string{strconv.Itoa(defaultSlotLimit), strconv.Itoa(calendarapi.MaxFreeSlots)}},
		{key: "mail.param.slot_to", want: []string{strconv.Itoa(slotWindowDays)}},
		{key: "mail.error.slot_window_long", params: map[string]any{textDays: slotWindowDays}, want: []string{strconv.Itoa(slotWindowDays)}},
	}
	for _, lang := range i18n.Languages() {
		for _, tc := range tests {
			t.Run(string(lang)+" "+tc.key, func(t *testing.T) {
				text, err := catalog.Message(lang, tc.key, tc.params)
				if err != nil {
					t.Fatal(err)
				}
				if got := digits.FindAllString(text, -1); !slices.Equal(got, tc.want) {
					t.Errorf("numbers in %q = %q, want %q", text, got, tc.want)
				}
			})
		}
	}
}
