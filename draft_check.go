package mail

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"golang.org/x/text/unicode/norm"
)

const (
	alertNoRecipient       = "no_recipient"
	alertEmptySubject      = "empty_subject"
	alertAttachmentMissing = "attachment_missing"
	alertExternalRecipient = "external_recipient"
	alertPrivateRepository = "private_repository"
	alertUnverifiedRepo    = "unverified_repository"
	alertOwnUnknown        = "own_address_unknown"
	maxProbedRepositories  = 5
	paramRepository        = "Repo"
	paramAddresses         = "Addresses"
	textQuotePrefix        = ">"
	textSignature          = "--"
	keyCheckNothing        = "mail.check.none"
	gitlabHost             = "gitlab.com"
)

func attachmentAnnouncements() []string {
	return []string{
		"pièce jointe", "pièces jointes", "ci-joint", "ci-jointe", "joint", "jointe", "joints", "jointes",
		"en pj", "attaché", "attachée", "attachés", "attachées", "attached", "attachment", "attachments", "enclosed",
	}
}

const ownerAndName = 2

var repositoryLink = regexp.MustCompile(`(?i)https?://(?:www\.)?(github\.com|gitlab\.com|codeberg\.org)((?:/[A-Za-z0-9_.-]+)+)`)

func reservedOwners() []string {
	return []string{"settings", "orgs", "features", "marketplace", "topics", "sponsors", "notifications", "login", "explore", "-"}
}

type alert struct {
	Code      string `json:"code"`
	Repo      string `json:"repo,omitempty"`
	Addresses string `json:"addresses,omitempty"`
}

type checkResult struct {
	Alerts []alert `json:"alerts"`
}

func check(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		identifier, _ := call.Value(paramID)
		draft, err := mailbox.visibleDraft(draftStore(mailbox.root), identifier)
		if err != nil {
			return contracts.OperationOutput{}, err
		}
		own, err := mailbox.ownAddress()
		if err != nil {
			return contracts.OperationOutput{}, err
		}
		return contracts.OperationOutput{Data: checkResult{Alerts: draftAlerts(ctx, probe, draft, own)}}, nil
	}
}

func draftAlerts(ctx context.Context, probe forgeProbe, draft Draft, own string) []alert {
	alerts := []alert{}
	if !hasRecipient(draft) {
		alerts = append(alerts, alert{Code: alertNoRecipient})
	}
	if strings.TrimSpace(draft.Subject) == "" {
		alerts = append(alerts, alert{Code: alertEmptySubject})
	}
	if announcesAttachment(draft.Body) && len(draft.Attachments) == 0 {
		alerts = append(alerts, alert{Code: alertAttachmentMissing})
	}
	alerts = append(alerts, externalAlerts(draft, own)...)
	return append(alerts, repositoryAlerts(ctx, probe, draft)...)
}

func hasRecipient(draft Draft) bool {
	return strings.TrimSpace(joinAddresses(draft.To, draft.Cc, draft.Bcc)) != ""
}

func announcesAttachment(body string) bool {
	for _, line := range strings.Split(norm.NFC.String(body), "\n") {
		if strings.TrimRight(line, " \r") == textSignature {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(line), textQuotePrefix) {
			continue
		}
		if announces(strings.ToLower(line), attachmentAnnouncements()) {
			return true
		}
	}
	return false
}

func announces(text string, phrases []string) bool {
	for _, phrase := range phrases {
		for start := 0; start < len(text); {
			found := strings.Index(text[start:], phrase)
			if found < 0 {
				break
			}
			begin := start + found
			if wholeWord(text, begin, begin+len(phrase)) {
				return true
			}
			start = begin + 1
		}
	}
	return false
}

func wholeWord(text string, begin, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:begin])
	after, _ := utf8.DecodeRuneInString(text[end:])
	return !isWordRune(before) && !isWordRune(after)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func externalAlerts(draft Draft, own string) []alert {
	recipients := recipientAddresses(draft.To, draft.Cc, draft.Bcc)
	if len(recipients) == 0 {
		return nil
	}
	if own == "" {
		return []alert{{Code: alertOwnUnknown}}
	}
	ownDomain := domainOf(own)
	var outside []string
	for _, address := range recipients {
		if domainOf(address) != ownDomain && !slices.ContainsFunc(outside, func(known string) bool { return strings.EqualFold(known, address) }) {
			outside = append(outside, address)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	return []alert{{Code: alertExternalRecipient, Addresses: strings.Join(outside, ", ")}}
}

func repositoryAlerts(ctx context.Context, probe forgeProbe, draft Draft) []alert {
	repos := linkedRepositories(draft)
	probed := repos[:min(len(repos), maxProbedRepositories)]
	ctx, cancel := context.WithTimeout(ctx, forgeTimeout)
	defer cancel()
	results := make([]repoVisibility, len(probed))
	var pending sync.WaitGroup
	for index := range probed {
		pending.Add(1)
		go func() {
			defer pending.Done()
			results[index] = probe.visibility(ctx, probed[index])
		}()
	}
	pending.Wait()
	var alerts []alert
	for index, repo := range probed {
		if found, flagged := visibilityAlert(results[index], repo); flagged {
			alerts = append(alerts, found)
		}
	}
	for _, repo := range repos[len(probed):] {
		alerts = append(alerts, alert{Code: alertUnverifiedRepo, Repo: repo.String()})
	}
	return alerts
}

func visibilityAlert(visibility repoVisibility, repo forgeRepo) (alert, bool) {
	switch visibility {
	case repoPrivate:
		return alert{Code: alertPrivateRepository, Repo: repo.String()}, true
	case repoUnverified:
		return alert{Code: alertUnverifiedRepo, Repo: repo.String()}, true
	case repoPublic:
	}
	return alert{}, false
}

func linkedRepositories(draft Draft) []forgeRepo {
	var found []forgeRepo
	for _, text := range []string{draft.Subject, unquotedLines(draft.Body)} {
		for _, match := range repositoryLink.FindAllStringSubmatch(text, -1) {
			repo, ok := forgeRepoAt(strings.ToLower(match[1]), match[2])
			if ok && !slices.ContainsFunc(found, func(known forgeRepo) bool { return sameRepository(known, repo) }) {
				found = append(found, repo)
			}
		}
	}
	return found
}

func sameRepository(known, repo forgeRepo) bool {
	return known.Host == repo.Host && strings.EqualFold(known.Owner, repo.Owner) && strings.EqualFold(known.Name, repo.Name)
}

func forgeRepoAt(host, path string) (forgeRepo, bool) {
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if host == gitlabHost {
		segments = withoutGitlabRoute(segments)
	} else {
		segments = segments[:min(ownerAndName, len(segments))]
	}
	if len(segments) < ownerAndName {
		return forgeRepo{}, false
	}
	for index := range segments {
		segments[index] = cleanSegment(segments[index])
		if !validSegment(segments[index]) {
			return forgeRepo{}, false
		}
	}
	if slices.ContainsFunc(reservedOwners(), func(owner string) bool { return strings.EqualFold(owner, segments[0]) }) {
		return forgeRepo{}, false
	}
	last := len(segments) - 1
	return forgeRepo{Host: host, Owner: strings.Join(segments[:last], "/"), Name: segments[last]}, true
}

func gitlabRoutes() []string {
	return []string{"-", "blame", "blob", "commits", "raw", "tree", "wikis"}
}

func withoutGitlabRoute(segments []string) []string {
	for index := range segments {
		if index >= ownerAndName && slices.Contains(gitlabRoutes(), segments[index]) {
			return segments[:index]
		}
	}
	return segments
}

func cleanSegment(segment string) string {
	return strings.TrimRight(strings.TrimSuffix(strings.TrimRight(segment, "."), ".git"), ".")
}

func validSegment(segment string) bool {
	return segment != "" && segment != "." && segment != ".."
}

func unquotedLines(body string) string {
	var kept []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), textQuotePrefix) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func checkText(view contracts.TextView) (string, error) {
	var result checkResult
	if err := json.Unmarshal(view.Data, &result); err != nil {
		return "", err
	}
	if len(result.Alerts) == 0 {
		return view.Text(keyCheckNothing, nil), nil
	}
	lines := make([]string, 0, len(result.Alerts))
	for _, item := range result.Alerts {
		lines = append(lines, view.Text("mail.check."+item.Code, map[string]any{paramRepository: item.Repo, paramAddresses: item.Addresses}))
	}
	return strings.Join(lines, "\n"), nil
}
