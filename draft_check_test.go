package mail

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

type failingTransport struct {
	t *testing.T
}

func (f failingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	f.t.Errorf("an unexpected request reached %s", request.URL)
	return nil, errors.New("refused by the test")
}

type hostRedirect struct {
	target *url.URL
	base   http.RoundTripper
}

func (h hostRedirect) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.URL.Scheme = h.target.Scheme
	clone.URL.Host = h.target.Host
	clone.Host = h.target.Host
	return h.base.RoundTrip(clone)
}

type forgeFake struct {
	client *http.Client
	mu     sync.Mutex
	seen   []string
}

func fakeForge(t *testing.T, routes map[string]int) *forgeFake {
	t.Helper()
	fake := &forgeFake{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.record(r.Method + " " + r.URL.Path)
		status, known := routes[r.URL.Path]
		if !known {
			status = http.StatusNotFound
		}
		if status == http.StatusFound {
			w.Header().Set("Location", "https://elsewhere.invalid/owner/public")
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	fake.client = defaultForgeClient()
	fake.client.Transport = hostRedirect{target: mustParse(t, server.URL), base: server.Client().Transport}
	return fake
}

func (f *forgeFake) record(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, line)
}

func (f *forgeFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func mustParse(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func alertCodes(alerts []alert) []string {
	codes := make([]string, 0, len(alerts))
	for _, item := range alerts {
		codes = append(codes, item.Code)
	}
	return codes
}

func TestAnEmptyDraftRaisesTheRecipientAndSubjectAlerts(t *testing.T) {
	probe := forgeProbe{client: &http.Client{Transport: failingTransport{t: t}}}
	got := alertCodes(draftAlerts(t.Context(), probe, Draft{}))
	want := []string{alertNoRecipient, alertEmptySubject}
	if !slices.Equal(got, want) {
		t.Errorf("alerts = %v, want %v", got, want)
	}
}

func TestAnAnnouncedAttachmentWithoutOneIsWarnedOutsideQuotes(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		files []draftAttachment
		want  bool
	}{
		{"french announcement", "Vous trouverez ci-joint le devis.", nil, true},
		{"french pièce jointe", "Voir la pièce jointe.", nil, true},
		{"english announcement", "The report is attached.", nil, true},
		{"announcement attached", "Please see the attachment", nil, true},
		{"quoted announcement only", "Merci.\n> voir la pièce jointe", nil, false},
		{"announcement with a file", "Ci-joint le devis.", []draftAttachment{{Name: "devis.pdf", Size: 3}}, false},
		{"no announcement", "Bonjour, à demain.", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			draft := Draft{To: "alice@example.test", Subject: "s", Body: tc.body, Attachments: tc.files}
			got := slices.Contains(alertCodes(draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, draft)), alertAttachmentMissing)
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
		want  bool
	}{
		{"same domain", Draft{From: "me@example.test", To: "bob@example.test", Subject: "s"}, false},
		{"other domain", Draft{From: "me@example.test", To: "bob@partner.test", Subject: "s"}, true},
		{"other domain in copy", Draft{From: "me@example.test", To: "bob@example.test", Cc: "x@partner.test", Subject: "s"}, true},
		{"no sender known", Draft{To: "bob@example.test", Subject: "s"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := slices.Contains(alertCodes(draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, tc.draft)), alertExternalRecipient)
			if got != tc.want {
				t.Errorf("external alert = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAPrivateOrUnverifiableRepositoryIsWarnedAndPublicOneIsNot(t *testing.T) {
	fake := fakeForge(t, map[string]int{
		"/owner/public":  http.StatusOK,
		"/owner/private": http.StatusNotFound,
		"/owner/broken":  http.StatusInternalServerError,
		"/owner/moved":   http.StatusFound,
	})
	draft := Draft{
		From:    "me@example.test",
		To:      "alice@example.test",
		Subject: "voir https://github.com/owner/private",
		Body:    "public: https://github.com/owner/public\nbroken: https://github.com/owner/broken\nmoved: https://github.com/owner/moved",
	}
	got := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft)
	want := []alert{
		{Code: alertPrivateRepository, Repo: "owner/private"},
		{Code: alertUnverifiedRepo, Repo: "owner/broken"},
		{Code: alertUnverifiedRepo, Repo: "owner/moved"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("alerts = %+v, want %+v", got, want)
	}
	for _, request := range fake.requests() {
		if !strings.HasPrefix(request, http.MethodHead+" /owner/") {
			t.Errorf("the probe sent %q, want only HEAD on owner/repo paths", request)
		}
	}
}

func TestAnUnknownHostOrPlainHttpLinkIsNeverProbed(t *testing.T) {
	probe := forgeProbe{client: &http.Client{Transport: failingTransport{t: t}}}
	draft := Draft{
		From:    "me@example.test",
		To:      "alice@example.test",
		Subject: "https://example.test/owner/repo http://github.com/owner/repo",
		Body:    "> https://github.com/owner/quoted",
	}
	if alerts := draftAlerts(t.Context(), probe, draft); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
}

func TestRepositoryLinksAreCappedAtFive(t *testing.T) {
	var links []string
	for index := range 7 {
		links = append(links, fmt.Sprintf("https://github.com/owner/repo%d", index))
	}
	repos := linkedRepositories(Draft{Body: strings.Join(links, " ")})
	if len(repos) != maxProbedRepositories {
		t.Errorf("probed %d repositories, want %d", len(repos), maxProbedRepositories)
	}
}

func TestTheThreeKnownForgeHostsAreRecognised(t *testing.T) {
	for _, host := range []string{"github.com", "gitlab.com", "codeberg.org"} {
		repos := linkedRepositories(Draft{Subject: "https://" + host + "/owner/repo.git"})
		if len(repos) != 1 || repos[0] != (forgeRepo{Host: host, Owner: "owner", Name: "repo.git"}) {
			t.Errorf("links on %s = %+v", host, repos)
		}
	}
}

func TestStatusesMapToVisibility(t *testing.T) {
	cases := map[int]repoVisibility{
		http.StatusOK:                  repoPublic,
		http.StatusUnauthorized:        repoPrivate,
		http.StatusForbidden:           repoPrivate,
		http.StatusNotFound:            repoPrivate,
		http.StatusFound:               repoUnverified,
		http.StatusInternalServerError: repoUnverified,
	}
	for status, want := range cases {
		if got := statusVisibility(status); got != want {
			t.Errorf("status %d = %v, want %v", status, got, want)
		}
	}
}

func TestAProbeFailureIsUnverifiedNotPrivate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	client := defaultForgeClient()
	client.Transport = hostRedirect{target: mustParse(t, server.URL), base: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	repo := forgeRepo{Host: "github.com", Owner: "owner", Name: "repo"}
	if got := (forgeProbe{client: client}).visibility(t.Context(), repo); got != repoUnverified {
		t.Errorf("visibility after a failed connection = %v, want repoUnverified", got)
	}
}

func TestCheckReportsNoWarningForACleanDraft(t *testing.T) {
	draft := Draft{From: "me@example.test", To: "bob@example.test", Subject: "Point", Body: "Bonjour."}
	if alerts := draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, draft); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
}

func TestCheckIsReadOnlyAndKeepsTheDraftAsItIs(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	created, err := writeDraft(t, instance, config, map[string]string{paramBody: "voir la pièce jointe"})
	if err != nil {
		t.Fatal(err)
	}
	output, err := runDraftOp(t, instance, config, operationCheck, map[string]string{paramID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	codes := alertCodes(decoded[checkResult](t, output.Data).Alerts)
	for _, want := range []string{alertNoRecipient, alertEmptySubject, alertAttachmentMissing} {
		if !slices.Contains(codes, want) {
			t.Errorf("check alerts = %v, missing %s", codes, want)
		}
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[Draft](t, read.Data); got.Subject != "" || got.Body != "voir la pièce jointe" {
		t.Errorf("check changed the draft: %+v", got)
	}
}
