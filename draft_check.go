package mail

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	maxProbedRepositories = 5
	paramRepository       = "Repo"
	paramAddresses        = "Addresses"
	keyCheckNothing       = "mail.check.none"
)

type checkResult struct {
	Alerts []mailbox.Alert `json:"alerts"`
}

func check(probe forgeProbe) func(context.Context, *account, contracts.OperationCall) (contracts.OperationOutput, error) {
	return func(ctx context.Context, box *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
		identifier, _ := call.Value(paramID)
		draft, err := box.drafting().visibleDraft(box.draftStore(), identifier)
		if err != nil {
			return contracts.OperationOutput{}, err
		}
		own, err := box.ownAddress()
		if err != nil {
			return contracts.OperationOutput{}, err
		}
		return contracts.OperationOutput{Data: checkResult{Alerts: draftAlerts(ctx, probe, draft, own)}}, nil
	}
}

func draftAlerts(ctx context.Context, probe forgeProbe, draft mailbox.Draft, own string) []mailbox.Alert {
	alerts := mailbox.DraftAlerts(draft, own)
	return append(alerts, repositoryAlerts(ctx, probe, mailbox.LinkedRepositories(draft))...)
}

func repositoryAlerts(ctx context.Context, probe forgeProbe, repos []mailbox.Repository) []mailbox.Alert {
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
	var alerts []mailbox.Alert
	for index, repo := range probed {
		if found, flagged := visibilityAlert(results[index], repo); flagged {
			alerts = append(alerts, found)
		}
	}
	for _, repo := range repos[len(probed):] {
		alerts = append(alerts, mailbox.Alert{Code: mailbox.AlertUnverifiedRepo, Repo: repo.String()})
	}
	return alerts
}

func visibilityAlert(visibility repoVisibility, repo mailbox.Repository) (mailbox.Alert, bool) {
	switch visibility {
	case repoPrivate:
		return mailbox.Alert{Code: mailbox.AlertPrivateRepository, Repo: repo.String()}, true
	case repoUnverified:
		return mailbox.Alert{Code: mailbox.AlertUnverifiedRepo, Repo: repo.String()}, true
	case repoPublic:
	}
	return mailbox.Alert{}, false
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
		lines = append(lines, view.Text("mail.check."+string(item.Code), map[string]any{paramRepository: item.Repo, paramAddresses: item.Addresses}))
	}
	return strings.Join(lines, "\n"), nil
}
