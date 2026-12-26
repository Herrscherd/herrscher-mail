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
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const testOwn = "me@example.test"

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

type forgeRoute struct {
	status   int
	location string
	delay    time.Duration
}

type forgeFake struct {
	client *http.Client
	mu     sync.Mutex
	seen   []string
}

func fakeForge(t *testing.T, routes map[string]forgeRoute) *forgeFake {
	t.Helper()
	fake := &forgeFake{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.record(r.Method + " " + r.URL.Path)
		route, known := routes[r.URL.Path]
		if !known {
			route.status = http.StatusNotFound
		}
		if route.delay > 0 {
			select {
			case <-time.After(route.delay):
			case <-r.Context().Done():
				return
			}
		}
		if route.location != "" {
			w.Header().Set("Location", route.location)
		}
		w.WriteHeader(route.status)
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

func alertCodes(alerts []mailbox.Alert) []mailbox.AlertCode {
	codes := make([]mailbox.AlertCode, 0, len(alerts))
	for _, item := range alerts {
		codes = append(codes, item.Code)
	}
	return codes
}

func TestAnEmptyDraftRaisesTheRecipientAndSubjectAlerts(t *testing.T) {
	probe := forgeProbe{client: &http.Client{Transport: failingTransport{t: t}}}
	got := alertCodes(draftAlerts(t.Context(), probe, mailbox.Draft{}, testOwn))
	want := []mailbox.AlertCode{mailbox.AlertNoRecipient, mailbox.AlertEmptySubject}
	if !slices.Equal(got, want) {
		t.Errorf("alerts = %v, want %v", got, want)
	}
}

func TestAnAnnouncedAttachmentWithoutOneIsWarnedOutsideQuotes(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		files []mailbox.DraftAttachment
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
		{"announcement with a file", "Ci-joint le devis.", []mailbox.DraftAttachment{{Name: "devis.pdf", Size: 3}}, false},
		{"no announcement", "Bonjour, à demain.", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			draft := mailbox.Draft{To: "alice@example.test", Subject: "s", Body: tc.body, Attachments: tc.files}
			got := slices.Contains(alertCodes(draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, draft, testOwn)), mailbox.AlertAttachmentMissing)
			if got != tc.want {
				t.Errorf("attachment alert = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnExternalRecipientIsWarnedAgainstTheSenderDomain(t *testing.T) {
	cases := []struct {
		name  string
		draft mailbox.Draft
		own   string
		want  mailbox.AlertCode
	}{
		{"same domain", mailbox.Draft{To: "bob@example.test", Subject: "s"}, testOwn, ""},
		{"other domain", mailbox.Draft{To: "bob@partner.test", Subject: "s"}, testOwn, mailbox.AlertExternalRecipient},
		{"other domain in copy", mailbox.Draft{To: "bob@example.test", Cc: "x@partner.test", Subject: "s"}, testOwn, mailbox.AlertExternalRecipient},
		{"sender not known yet", mailbox.Draft{To: "bob@example.test", Subject: "s"}, "", mailbox.AlertOwnUnknown},
		{"no recipient, sender not known", mailbox.Draft{Subject: "s"}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			codes := alertCodes(draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, tc.draft, tc.own))
			if tc.want == "" {
				if slices.ContainsFunc(codes, func(code mailbox.AlertCode) bool {
					return code == mailbox.AlertExternalRecipient || code == mailbox.AlertOwnUnknown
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
	draft := mailbox.Draft{To: "bob@partner.test, Bob@partner.test", Cc: "carl@partner.test", Subject: "s"}
	alerts := draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, draft, testOwn)
	want := []mailbox.Alert{{Code: mailbox.AlertExternalRecipient, Addresses: "bob@partner.test, carl@partner.test"}}
	if !slices.Equal(alerts, want) {
		t.Errorf("alerts = %+v, want %+v", alerts, want)
	}
}

func TestAPrivateOrUnverifiableRepositoryIsWarnedAndPublicOneIsNot(t *testing.T) {
	fake := fakeForge(t, map[string]forgeRoute{
		"/owner/public":  {status: http.StatusOK},
		"/owner/private": {status: http.StatusNotFound},
		"/owner/broken":  {status: http.StatusInternalServerError},
		"/owner/moved":   {status: http.StatusFound, location: "https://elsewhere.invalid/owner/public"},
	})
	draft := mailbox.Draft{
		To:      "alice@example.test",
		Subject: "voir https://github.com/owner/private",
		Body:    "public: https://github.com/owner/public\nbroken: https://github.com/owner/broken\nmoved: https://github.com/owner/moved",
	}
	got := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft, testOwn)
	want := []mailbox.Alert{
		{Code: mailbox.AlertPrivateRepository, Repo: "github.com/owner/private"},
		{Code: mailbox.AlertUnverifiedRepo, Repo: "github.com/owner/broken"},
		{Code: mailbox.AlertUnverifiedRepo, Repo: "github.com/owner/moved"},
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

func TestARepositoryRedirectedToTheSignInOfItsForgeIsPrivate(t *testing.T) {
	for host, signIn := range map[string]string{
		"gitlab.com":   "https://gitlab.com/users/sign_in",
		"codeberg.org": "/user/login?redirect_to=%2fowner%2fproject",
	} {
		t.Run(host, func(t *testing.T) {
			fake := fakeForge(t, map[string]forgeRoute{"/owner/project": {status: http.StatusSeeOther, location: signIn}})
			draft := mailbox.Draft{To: "alice@example.test", Subject: "s", Body: "https://" + host + "/owner/project"}
			got := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft, testOwn)
			want := []mailbox.Alert{{Code: mailbox.AlertPrivateRepository, Repo: host + "/owner/project"}}
			if !slices.Equal(got, want) {
				t.Errorf("alerts = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRepositoriesBeyondTheProbeCapAreUnverifiedAndNotRequested(t *testing.T) {
	routes := make(map[string]forgeRoute)
	var links []string
	for index := range maxProbedRepositories {
		routes[fmt.Sprintf("/owner/repo%d", index)] = forgeRoute{status: http.StatusOK}
		links = append(links, fmt.Sprintf("https://github.com/owner/repo%d", index))
	}
	links = append(links, "https://github.com/owner/repo5")
	fake := fakeForge(t, routes)
	draft := mailbox.Draft{To: "alice@example.test", Subject: "s", Body: strings.Join(links, " ")}
	got := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft, testOwn)
	want := []mailbox.Alert{{Code: mailbox.AlertUnverifiedRepo, Repo: "github.com/owner/repo5"}}
	if !slices.Equal(got, want) {
		t.Errorf("alerts = %+v, want %+v", got, want)
	}
	for _, request := range fake.requests() {
		if strings.Contains(request, "/owner/repo5") {
			t.Errorf("the probe sent %q, want no request for the repository beyond the cap", request)
		}
	}
}

func TestTheRepositoryProbesRunInParallelUnderOneDeadline(t *testing.T) {
	routes := make(map[string]forgeRoute)
	var links []string
	for index := range maxProbedRepositories {
		path := fmt.Sprintf("/owner/slow%d", index)
		routes[path] = forgeRoute{status: http.StatusOK, delay: time.Second}
		links = append(links, "https://github.com"+path)
	}
	fake := fakeForge(t, routes)
	draft := mailbox.Draft{To: "alice@example.test", Subject: "s", Body: strings.Join(links, " ")}
	started := time.Now()
	if alerts := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft, testOwn); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
	if elapsed := time.Since(started); elapsed >= 4*time.Second {
		t.Errorf("five one-second probes took %s, want them in parallel", elapsed)
	}
}

func TestAnUnknownHostIsNeverProbed(t *testing.T) {
	probe := forgeProbe{client: &http.Client{Transport: failingTransport{t: t}}}
	draft := mailbox.Draft{
		To:      "alice@example.test",
		Subject: "https://example.test/owner/repo",
		Body:    "> https://github.com/owner/quoted",
	}
	if alerts := draftAlerts(t.Context(), probe, draft, testOwn); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
}

func TestAPlainHttpLinkIsProbedOnlyOverHttps(t *testing.T) {
	fake := fakeForge(t, map[string]forgeRoute{"/owner/repo": {status: http.StatusOK}})
	logged := &requestLog{base: fake.client.Transport}
	draft := mailbox.Draft{
		To:      "alice@example.test",
		Subject: "voir http://github.com/owner/repo",
	}
	if alerts := draftAlerts(t.Context(), forgeProbe{client: &http.Client{Transport: logged}}, draft, testOwn); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none for a public repository", alerts)
	}
	if !slices.Equal(logged.urls, []string{"https://github.com/owner/repo"}) {
		t.Errorf("requested urls = %q, want one https request to the bare host", logged.urls)
	}
}

func TestAReservedGithubOwnerIsNotProbedWhateverItsCase(t *testing.T) {
	probe := forgeProbe{client: &http.Client{Transport: failingTransport{t: t}}}
	draft := mailbox.Draft{
		To:      "alice@example.test",
		Subject: "https://github.com/Settings/x https://github.com/SETTINGS/y",
	}
	if alerts := draftAlerts(t.Context(), probe, draft, testOwn); len(alerts) != 0 {
		t.Errorf("alerts = %+v, want none", alerts)
	}
}

func TestRepositoryLinksDifferingOnlyByCaseAreProbedOnce(t *testing.T) {
	fake := fakeForge(t, make(map[string]forgeRoute))
	draft := mailbox.Draft{
		To:      "alice@example.test",
		Subject: "https://github.com/Owner/Repo",
		Body:    "et https://github.com/owner/repo",
	}
	alerts := draftAlerts(t.Context(), forgeProbe{client: fake.client}, draft, testOwn)
	if len(alerts) != 1 {
		t.Errorf("alerts = %+v, want one private repository alert", alerts)
	}
	if got := fake.requests(); len(got) != 1 {
		t.Errorf("requests = %q, want one probe", got)
	}
}

type requestLog struct {
	base http.RoundTripper
	mu   sync.Mutex
	urls []string
}

func (r *requestLog) RoundTrip(request *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.urls = append(r.urls, request.URL.Scheme+"://"+request.URL.Host+request.URL.Path)
	r.mu.Unlock()
	return r.base.RoundTrip(request)
}

func TestRepositoryLinksAreCappedAtFive(t *testing.T) {
	var links []string
	for index := range 7 {
		links = append(links, fmt.Sprintf("https://github.com/owner/repo%d", index))
	}
	repos := mailbox.LinkedRepositories(mailbox.Draft{Body: strings.Join(links, " ")})
	if len(repos) != 7 {
		t.Errorf("found %d repositories, want all 7 listed so the cap can mark the extra ones", len(repos))
	}
}

func TestTheThreeKnownForgeHostsAreRecognised(t *testing.T) {
	for _, host := range []string{"github.com", "gitlab.com", "codeberg.org"} {
		repos := mailbox.LinkedRepositories(mailbox.Draft{Subject: "https://" + host + "/owner/repo"})
		if len(repos) != 1 || repos[0] != (mailbox.Repository{Host: host, Owner: "owner", Name: "repo"}) {
			t.Errorf("links on %s = %+v", host, repos)
		}
	}
}

func TestLinkSuffixesAndCaseAreCleanedBeforeProbing(t *testing.T) {
	cases := map[string]mailbox.Repository{
		"https://github.com/a/b.":           {Host: "github.com", Owner: "a", Name: "b"},
		"https://github.com/owner/repo.git": {Host: "github.com", Owner: "owner", Name: "repo"},
		"https://GitHub.com/owner/repo":     {Host: "github.com", Owner: "owner", Name: "repo"},
	}
	for link, want := range cases {
		repos := mailbox.LinkedRepositories(mailbox.Draft{Body: "voir " + link})
		if len(repos) != 1 || repos[0] != want {
			t.Errorf("links in %q = %+v, want %+v", link, repos, want)
		}
	}
}

func TestGitlabNestedGroupsAreKeptAndOnlyTheDashRouteIsCut(t *testing.T) {
	cases := map[string][]mailbox.Repository{
		"https://gitlab.com/group/sub/project/-/tree/main": {{Host: "gitlab.com", Owner: "group/sub", Name: "project"}},
		"https://gitlab.com/group/sub/tree/tools":          {{Host: "gitlab.com", Owner: "group/sub/tree", Name: "tools"}},
		"https://gitlab.com/group/-/settings":              nil,
	}
	for link, want := range cases {
		if repos := mailbox.LinkedRepositories(mailbox.Draft{Body: link}); !slices.Equal(repos, want) {
			t.Errorf("repositories in %q = %+v, want %+v", link, repos, want)
		}
	}
}

func TestReservedGithubPagesAreNotRepositories(t *testing.T) {
	for _, link := range []string{"https://github.com/settings/profile", "https://github.com/orgs/acme", "https://github.com/owner"} {
		if repos := mailbox.LinkedRepositories(mailbox.Draft{Body: link}); len(repos) != 0 {
			t.Errorf("repositories in %s = %+v, want none", link, repos)
		}
	}
}

func TestStatusesMapToVisibility(t *testing.T) {
	repo := mailbox.Repository{Host: "github.com", Owner: "owner", Name: "repo"}
	cases := []struct {
		name     string
		status   int
		location string
		want     repoVisibility
	}{
		{"public", http.StatusOK, "", repoPublic},
		{"unauthorized", http.StatusUnauthorized, "", repoPrivate},
		{"forbidden", http.StatusForbidden, "", repoPrivate},
		{"not found", http.StatusNotFound, "", repoPrivate},
		{"redirect to sign-in on the same host", http.StatusFound, "https://github.com/login?return_to=x", repoPrivate},
		{"redirect to another host", http.StatusFound, "https://elsewhere.invalid/users/sign_in", repoUnverified},
		{"redirect elsewhere on the host", http.StatusFound, "https://github.com/owner/other", repoUnverified},
		{"server error", http.StatusInternalServerError, "", repoUnverified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := statusVisibility(tc.status, tc.location, repo); got != tc.want {
				t.Errorf("status %d location %q = %v, want %v", tc.status, tc.location, got, tc.want)
			}
		})
	}
}

func TestAProbeFailureIsUnverifiedNotPrivate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close()
	client := defaultForgeClient()
	client.Transport = hostRedirect{target: mustParse(t, server.URL), base: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	repo := mailbox.Repository{Host: "github.com", Owner: "owner", Name: "repo"}
	if got := (forgeProbe{client: client}).visibility(t.Context(), repo); got != repoUnverified {
		t.Errorf("visibility after a failed connection = %v, want repoUnverified", got)
	}
}

func TestCheckReportsNoWarningForACleanDraft(t *testing.T) {
	draft := mailbox.Draft{To: "bob@example.test", Subject: "Point", Body: "Bonjour."}
	if alerts := draftAlerts(t.Context(), forgeProbe{client: http.DefaultClient}, draft, testOwn); len(alerts) != 0 {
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
	for _, want := range []mailbox.AlertCode{mailbox.AlertNoRecipient, mailbox.AlertEmptySubject, mailbox.AlertAttachmentMissing} {
		if !slices.Contains(codes, want) {
			t.Errorf("check alerts = %v, missing %s", codes, want)
		}
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: created.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[mailbox.Draft](t, read.Data); got.Subject != "" || got.Body != "voir la pièce jointe" {
		t.Errorf("check changed the draft: %+v", got)
	}
}
