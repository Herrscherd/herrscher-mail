package mailbox

import (
	"testing"
	"time"
)

func departure() time.Time {
	return noon().Add(DepartDelay)
}

func TestAQueuedMessageWaitsUntilItsDepartureThenDeparts(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingQueued, Departs: departure()}
	if got := record.Next(departure().Add(-time.Second)); got != StepWait {
		t.Fatalf("Next before departure = %v, want StepWait", got)
	}
	if got := record.Next(departure()); got != StepDepart {
		t.Fatalf("Next at departure = %v, want StepDepart", got)
	}
}

func TestTheNextStepOfAMessagePastItsDepartureFollowsItsState(t *testing.T) {
	want := map[OutgoingState]OutgoingStep{
		OutgoingQueued:     StepDepart,
		OutgoingSending:    StepSettleStale,
		OutgoingReturning:  StepFinishReturn,
		OutgoingSent:       StepTidy,
		OutgoingUncertain:  StepWait,
		OutgoingBlocked:    StepWait,
		OutgoingUnreadable: StepWait,
	}
	for state, step := range want {
		if got := (Outgoing{State: state, Departs: noon()}).Next(departure()); got != step {
			t.Errorf("Next of a %s message = %v, want %v", state, got, step)
		}
	}
}

func TestTheDepartureOfADueMessageFollowsExclusionLatenessAndRetry(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingQueued, Departs: noon()}
	late := Outgoing{ID: "a2", State: OutgoingQueued, Departs: noon().Add(-lateAfter - time.Minute)}
	cases := []struct {
		name       string
		record     Outgoing
		excluded   bool
		retryWaits bool
		want       Departure
	}{
		{"excluded blocks before anything else", late, true, true, DepartureBlock},
		{"late returns to the draft", late, false, true, DepartureReturnLate},
		{"a retry holds a due message", record, false, true, DepartureHold},
		{"a due message departs", record, false, false, DepartureSend},
		{"a message not yet due waits even when excluded", Outgoing{State: OutgoingQueued, Departs: noon().Add(time.Minute)}, true, false, DepartureHold},
		{"a sent message is never sent again", Outgoing{State: OutgoingSent, Departs: noon().Add(-time.Minute)}, false, false, DepartureHold},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.record.Departure(noon(), tc.excluded, tc.retryWaits); got != tc.want {
				t.Fatalf("Departure = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAMessageCanBeCancelledOnlyWhileBlockedOrBeforeItsDeparture(t *testing.T) {
	if !(Outgoing{State: OutgoingQueued, Departs: departure()}).Cancellable(noon()) {
		t.Fatal("a queued message before its departure is not cancellable")
	}
	if (Outgoing{State: OutgoingQueued, Departs: departure()}).Cancellable(departure()) {
		t.Fatal("a queued message at its departure is cancellable")
	}
	if !(Outgoing{State: OutgoingBlocked}).Cancellable(departure().Add(time.Hour)) {
		t.Fatal("a blocked message is not cancellable")
	}
	if (Outgoing{State: OutgoingSent}).Cancellable(noon()) {
		t.Fatal("a sent message is cancellable")
	}
}

func TestAMessageIsResolvableOnlyWhenItsOutcomeIsUnknown(t *testing.T) {
	for _, state := range []OutgoingState{OutgoingQueued, OutgoingSending, OutgoingSent, OutgoingBlocked, OutgoingReturning} {
		if (Outgoing{State: state}).Resolvable() {
			t.Fatalf("a %s message is resolvable", state)
		}
	}
	if !(Outgoing{State: OutgoingUncertain}).Resolvable() {
		t.Fatal("an uncertain message is not resolvable")
	}
}

func TestASentMessageLosesItsDraftAndKeepsItsStateTimes(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingSending, Draft: Draft{Subject: "Bonjour", Body: "texte"}}
	sent := record.MarkSent(noon(), true)
	if sent.State != OutgoingSent || sent.Draft.Subject != "" || sent.Draft.Body != "" {
		t.Fatalf("sent message = %+v, want the sent state and no draft content", sent)
	}
	if !sent.Updated.Equal(noon()) || sent.Updated.Location() != time.UTC {
		t.Fatalf("updated = %v, want %v in UTC", sent.Updated, noon())
	}
	if !sent.CopyWaits() {
		t.Fatal("a sent message with a copy to keep does not report its copy as waiting")
	}
	kept := sent.CopyKept()
	if kept.CopyWaits() || !kept.Updated.Equal(sent.Updated) {
		t.Fatalf("kept copy = %+v, want no copy waiting and the same updated time", kept)
	}
	if record.MarkSent(noon(), false).CopyWaits() {
		t.Fatal("a sent message without a copy to keep reports a copy waiting")
	}
}

func TestABlockedMessageIsListedWithoutSubjectOrRecipients(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingBlocked, Departs: departure(), Draft: Draft{Subject: "Secret"}}
	entry := record.Entry(false, "bob@partner.test")
	if entry.Subject != "" || entry.Recipients != "" {
		t.Fatalf("blocked entry = %+v, want no subject and no recipients", entry)
	}
	if !entry.Departs.Equal(departure()) {
		t.Fatalf("blocked entry departs = %v, want %v", entry.Departs, departure())
	}
}

func TestAnExcludedMessageIsListedWithItsIdentifierAndStateOnly(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingQueued, Departs: departure(), Draft: Draft{Subject: "Bonjour"}}
	if entry := record.Entry(true, "bob@partner.test"); entry != (OutgoingEntry{ID: "a1", State: OutgoingQueued}) {
		t.Fatalf("excluded entry = %+v, want only the identifier and state", entry)
	}
}

func TestAQueuedMessageIsListedWithItsSubjectAndRecipients(t *testing.T) {
	record := Outgoing{ID: "a1", State: OutgoingQueued, Departs: departure(), Draft: Draft{Subject: "Bonjour"}}
	entry := record.Entry(false, "bob@partner.test")
	if entry.Subject != "Bonjour" || entry.Recipients != "bob@partner.test" {
		t.Fatalf("queued entry = %+v, want its subject and recipients", entry)
	}
}
