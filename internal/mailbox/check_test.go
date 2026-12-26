package mailbox

import (
	"slices"
	"testing"
)

const (
	ownAddress       = "me@example.test"
	otherDomainAlias = "sales@other.test"
)

func alertCodes(alerts []Alert) []AlertCode {
	codes := make([]AlertCode, 0, len(alerts))
	for _, item := range alerts {
		codes = append(codes, item.Code)
	}
	return codes
}

func TestAnAnnouncedAttachmentWithoutOneIsWarnedOutsideQuotes(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		files []DraftAttachment
		want  bool
	}{
		{"french announcement", "Vous trouverez ci-joint le devis.", nil, true},
		{"french pièce jointe", "Voir la pièce jointe.", nil, true},
		{"english announcement", "The report is attached.", nil, true},
		{"announcement attached", "Please see the attachment", nil, true},
		{"decomposed accents are composed first", "Voir la pie\u0300ce jointe.", nil, true},
		{"quoted announcement only", "Merci.\n> voir la pièce jointe", nil, false},
		{"announcement after the signature", "Merci.\n--\nVoir la pièce jointe", nil, false},
		{"signature with trailing blank", "Merci.\n-- \nVoir la pièce jointe", nil, false},
		{"word inside another word", "Nous agissons conjointement.", nil, false},
		{"feminine announcement attachée", "Je vous envoie la facture attachée.", nil, true},
		{"plural announcement attachés", "Les documents attachés sont à relire.", nil, true},
		{"plural announcement attachées", "Voir les fichiers attachées.", nil, true},
		{"announcement with a file", "Ci-joint le devis.", []DraftAttachment{{Name: "devis.pdf", Size: 3}}, false},
		{"no announcement", "Bonjour, à demain.", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			draft := Draft{To: "alice@example.test", Subject: "s", Body: tc.body, Attachments: tc.files}
			got := slices.Contains(alertCodes(DraftAlerts(draft, ownAddress)), AlertAttachmentMissing)
			if got != tc.want {
				t.Errorf("attachment alert = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnExternalRecipientIsWarnedAgainstTheSenderDomain(t *testing.T) {
	cases := []struct {
		name  string
		draft Draft
		own   string
		want  AlertCode
	}{
		{"same domain", Draft{To: "bob@example.test", Subject: "s"}, ownAddress, ""},
		{"other domain", Draft{To: "bob@partner.test", Subject: "s"}, ownAddress, AlertExternalRecipient},
		{"other domain in copy", Draft{To: "bob@example.test", Cc: "x@partner.test", Subject: "s"}, ownAddress, AlertExternalRecipient},
		{"sender not known yet", Draft{To: "bob@example.test", Subject: "s"}, "", alertOwnUnknown},
		{"no recipient, sender not known", Draft{Subject: "s"}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			codes := alertCodes(DraftAlerts(tc.draft, tc.own))
			if tc.want == "" {
				if slices.ContainsFunc(codes, func(code AlertCode) bool {
					return code == AlertExternalRecipient || code == alertOwnUnknown
				}) {
					t.Errorf("alerts = %v, want no sender alert", codes)
				}
				return
			}
			if !slices.Contains(codes, tc.want) {
				t.Errorf("alerts = %v, want %s", codes, tc.want)
			}
		})
	}
}

func TestExternalRecipientsAreListedOncePerAddress(t *testing.T) {
	draft := Draft{To: "bob@partner.test, Bob@partner.test", Cc: "carl@partner.test", Subject: "s"}
	alerts := DraftAlerts(draft, ownAddress)
	want := []Alert{{Code: AlertExternalRecipient, Addresses: "bob@partner.test, carl@partner.test"}}
	if !slices.Equal(alerts, want) {
		t.Errorf("alerts = %+v, want %+v", alerts, want)
	}
}

func TestAnEmptyDraftRaisesTheRecipientAndSubjectAlerts(t *testing.T) {
	got := alertCodes(DraftAlerts(Draft{}, ownAddress))
	want := []AlertCode{AlertNoRecipient, AlertEmptySubject}
	if !slices.Equal(got, want) {
		t.Errorf("alerts = %v, want %v", got, want)
	}
}

func TestCheckReportsNoWarningForACleanDraft(t *testing.T) {
	draft := Draft{To: "bob@example.test", Subject: "Point", Body: "Bonjour."}
	if alerts := DraftAlerts(draft, ownAddress); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
}

func TestAnAliasOnAnotherDomainMakesItsRecipientsExternal(t *testing.T) {
	alerts := DraftAlerts(Draft{From: otherDomainAlias, To: "bob@other.test"}, ownAddress)
	if !slices.ContainsFunc(alerts, func(item Alert) bool { return item.Code == AlertExternalRecipient }) {
		t.Errorf("alerts = %+v, want the recipient flagged external for the other domain", alerts)
	}
	if alerts := DraftAlerts(Draft{From: otherDomainAlias, To: "carol@example.test"}, ownAddress); !slices.ContainsFunc(alerts, func(item Alert) bool { return item.Code == AlertExternalRecipient }) {
		t.Errorf("alerts = %+v, want a colleague on the mailbox domain flagged when sent from another domain", alerts)
	}
	if alerts := DraftAlerts(Draft{From: ownAddress, To: "bob@example.test", Subject: "s"}, ownAddress); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none for a colleague on the mailbox domain", alerts)
	}
}
