// Package mail is the herrscher connector for Gmail, read only and synced by the daemon.
package mail

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	// Family is the first word of the connector's verbs.
	Family = "mail"
	// ListMessages is the most messages a listing returns.
	ListMessages = 200
	// SyncEvery is the period at which the daemon runs the local departures of each mailbox.
	SyncEvery = 5 * time.Second

	googleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleExchangeURL = "https://oauth2.googleapis.com/token"

	listDataBytes     = 4 << 20
	draftListBytes    = 8 << 20
	messageDataBytes  = 1 << 20
	paramMailbox      = "mailbox"
	paramFolder       = "folder"
	paramLabel        = "label"
	paramID           = "id"
	paramIDs          = "ids"
	paramTo           = "to"
	paramAction       = "action"
	paramUntil        = "until"
	paramAccept       = "accept"
	paramAs           = "as"
	attachAsLink      = "link"
	operationLs       = "ls"
	operationRead     = "read"
	operationLabels   = "labels"
	operationMark     = "mark"
	operationLabel    = "label"
	operationMove     = "move"
	operationSnooze   = "snooze"
	operationFolders  = "folders"
	operationDraft    = "draft"
	operationSend     = "send"
	operationSchedule = "schedule"
	operationCancel   = "cancel"
	operationOutbox   = "outbox"
	operationResolve  = "resolve"
	kindGmail         = "gmail"
	settingExclude    = "exclude"
	settingClientID   = "client_id"
	resourceMailbox   = contracts.Resource("boîte")
)

// Connector declares the mail connector.
func Connector() *connector.Connector {
	return newConnector(defaultClient(), defaultForgeClient(), gmailAPI, defaultBackoff, remoteInterval)
}

func newConnector(client, forge *http.Client, api string, backoff, remote time.Duration) *connector.Connector {
	return newConnectorWith(disk.OSFiles(), time.Now, client, forge, api, backoff, remote)
}

func newConnectorWith(files disk.Files, clock func() time.Time, client, forge *http.Client, api string, backoff, remote time.Duration) *connector.Connector {
	guards := newGuardTable(remote)
	probe := forgeProbe{client: forge}
	operations := slices.Concat(
		listingOperations(),
		ruleOperations(),
		readingOperations(),
		writeOperations(),
		draftOperations(probe),
		sendOperations(probe),
		followupOperations(),
		digestOperations(),
		linkOperations(),
	)
	return connector.New(
		Family, kinds(), buildFactory(client, api, backoff, guards, files, clock),
		operations...,
	).WithHooks(connectorHooks(client, api, backoff, guards, files, clock))
}

func connectorHooks(client *http.Client, api string, backoff time.Duration, guards *guardTable, files disk.Files, clock func() time.Time) connector.Hooks {
	return connector.Hooks{
		Holds:        holds,
		Forget:       forget,
		Sync:         syncMailbox(client, api, backoff, guards, files, clock),
		SyncEvery:    SyncEvery,
		Notify:       notifyOperator(guards),
		NotifyEvery:  SyncEvery,
		Acknowledge:  acknowledgeOperator(guards),
		Peer:         newMetadataSearch(api, client, backoff).peer,
		DeclarePeers: declaredPeers,
	}
}

func mailboxParam() connector.OperationParam {
	return connector.OperationParam{Name: paramMailbox, Help: "mail.param.mailbox", Role: connector.ParamTarget, Required: true}
}

func folderParam() connector.OperationParam {
	return connector.OperationParam{Name: paramFolder, Help: "mail.param.folder", Role: connector.ParamScopedPath, Required: true}
}

func idsParam() connector.OperationParam {
	return connector.OperationParam{Name: paramIDs, Help: "mail.param.ids", Role: connector.ParamValue, Required: true}
}

func choiceParam(name, help string, required bool) connector.OperationParam {
	return connector.OperationParam{Name: name, Help: help, Role: connector.ParamValue, Required: required}
}

func acceptParam() connector.OperationParam {
	return connector.OperationParam{Name: paramAccept, Help: "mail.param.accept", Role: connector.ParamValue, OperatorOnly: true}
}

func kinds() []connector.Kind {
	return []connector.Kind{
		imapKind(),
		{
			Name: kindGmail, Help: "mail.kind.gmail", SignIn: connector.SignInOAuth,
			OAuth: connector.OAuthEndpoint{
				AuthURL:         googleAuthURL,
				TokenURL:        googleExchangeURL,
				ClientIDSetting: settingClientID,
				Scopes:          []string{gmailModifyScope},
			},
			Settings: []connector.Setting{
				{Key: settingClientID, Help: "mail.setting.client_id", Required: true},
				{Key: settingExclude, Help: "mail.setting.exclude"},
				{Key: settingFollowup, Help: "mail.setting.followup"},
				{Key: settingCalendar, Help: "mail.setting.calendar"},
				{Key: settingDrive, Help: "mail.setting.drive"},
			},
		},
	}
}

func buildFactory(client *http.Client, api string, backoff time.Duration, guards *guardTable, files disk.Files, clock func() time.Time) connector.Factory[*account] {
	return func(_ context.Context, config connector.Config, secrets connector.Secrets) (*account, error) {
		return newAccount(config, api, client, backoff, secrets, guards, files, clock)
	}
}

func checkGroup(box *account, group string, grouped bool) error {
	if !grouped {
		return nil
	}
	_, err := ruleNamed(box, group)
	return err
}

func list(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	folder, given := call.Value(paramFolder)
	if !given {
		folder = mailbox.DefaultFolder
	}
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	if !layout.Known(folder) {
		return connector.OperationOutput{}, ErrUnknownFolder
	}
	messages, err := box.visible()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	wanted, filtered := call.Value(paramLabel)
	group, grouped := call.Value(paramGroup)
	if groupErr := checkGroup(box, group, grouped); groupErr != nil {
		return connector.OperationOutput{}, groupErr
	}
	summaries := make([]summary, 0, len(messages))
	for index := range messages {
		if !layout.In(messages[index], folder) {
			continue
		}
		if filtered && !messages[index].HasLabel(layout.Names, wanted) {
			continue
		}
		if grouped && !slices.Contains(messages[index].RulesMatched, group) {
			continue
		}
		summaries = append(summaries, summarize(messages[index], layout))
	}
	truncated := len(summaries) > ListMessages
	if truncated {
		summaries = summaries[:ListMessages]
	}
	return connector.OperationOutput{Data: summaries, Meta: listing{Truncated: truncated}}, nil
}

func read(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	id, _ := call.Value(paramID)
	message, err := box.message(id)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	links, err := lib.Links()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	view := full(message, layout)
	view.Links = linkViewsOf(links, message.ID)
	return connector.OperationOutput{Data: view}, nil
}

func labels(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	found, err := box.labelList()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	if found == nil {
		found = []mailbox.Label{}
	}
	return connector.OperationOutput{Data: found}, nil
}

func holds(_ context.Context, dir string, instance contracts.ConnectorName) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, instance.String()))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func forget(_ context.Context, config connector.Config) error {
	if config.Dir == "" {
		return nil
	}
	return os.RemoveAll(filepath.Join(config.Dir, config.Instance.String()))
}

func syncMailbox(client *http.Client, api string, backoff time.Duration, guards *guardTable, files disk.Files, clock func() time.Time) func(context.Context, connector.Config, connector.Secrets) error {
	return func(ctx context.Context, config connector.Config, secrets connector.Secrets) error {
		box, err := newAccount(config, api, client, backoff, secrets, guards, files, clock)
		if err != nil {
			return err
		}
		return box.sync(ctx)
	}
}
