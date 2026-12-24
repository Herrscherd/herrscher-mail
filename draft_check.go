package mail

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	alertNoRecipient       = "no_recipient"
	alertEmptySubject      = "empty_subject"
	alertAttachmentMissing = "attachment_missing"
	alertExternalRecipient = "external_recipient"
	alertPrivateRepository = "private_repository"
	alertUnverifiedRepo    = "unverified_repository"
	maxProbedRepositories  = 5
	paramRepository        = "Repo"
	textQuotePrefix        = ">"
	keyCheckNothing        = "mail.check.none"
)

func attachmentAnnouncements() []string {
	return []string{"pièce jointe", "pièces jointes", "ci-joint", "ci-jointe", "attached", "attachment"}
}

var repositoryLink = regexp.MustCompile(`https://(github\.com|gitlab\.com|codeberg\.org)/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)`)

type alert struct {
	Code string `json:"code"`
	Repo string `json:"repo,omitempty"`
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
		return contracts.OperationOutput{Data: checkResult{Alerts: draftAlerts(ctx, probe, draft)}}, nil
	}
}

func draftAlerts(ctx context.Context, probe forgeProbe, draft Draft) []alert {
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
	if external(draft) {
		alerts = append(alerts, alert{Code: alertExternalRecipient})
	}
	return append(alerts, repositoryAlerts(ctx, probe, draft)...)
}

func hasRecipient(draft Draft) bool {
	return strings.TrimSpace(joinAddresses(draft.To, draft.Cc, draft.Bcc)) != ""
}

func announcesAttachment(body string) bool {
	for _, line := range strings.Split(strings.ToLower(body), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), textQuotePrefix) {
			continue
		}
		if containsAny(line, attachmentAnnouncements()) {
			return true
		}
	}
	return false
}

func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func external(draft Draft) bool {
	own := domainOf(draft.From)
	for _, header := range []string{draft.To, draft.Cc, draft.Bcc} {
		for _, domain := range domainsOf(header) {
			if domain != own {
				return true
			}
		}
	}
	return false
}

func repositoryAlerts(ctx context.Context, probe forgeProbe, draft Draft) []alert {
	var alerts []alert
	for _, repo := range linkedRepositories(draft) {
		switch probe.visibility(ctx, repo) {
		case repoPrivate:
			alerts = append(alerts, alert{Code: alertPrivateRepository, Repo: repo.String()})
		case repoUnverified:
			alerts = append(alerts, alert{Code: alertUnverifiedRepo, Repo: repo.String()})
		case repoPublic:
		}
	}
	return alerts
}

func linkedRepositories(draft Draft) []forgeRepo {
	var found []forgeRepo
	for _, text := range []string{draft.Subject, unquotedLines(draft.Body)} {
		for _, match := range repositoryLink.FindAllStringSubmatch(text, -1) {
			repo := forgeRepo{Host: match[1], Owner: match[2], Name: match[3]}
			if !slices.Contains(found, repo) {
				found = append(found, repo)
			}
		}
	}
	if len(found) > maxProbedRepositories {
		found = found[:maxProbedRepositories]
	}
	return found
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
		lines = append(lines, view.Text("mail.check."+item.Code, map[string]any{paramRepository: item.Repo}))
	}
	return strings.Join(lines, "\n"), nil
}
