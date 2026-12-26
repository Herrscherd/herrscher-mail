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
func Connector() *contracts.Connector {
	return newConnector(defaultClient(), defaultForgeClient(), gmailAPI, defaultBackoff, remoteInterval)
}

func newConnector(client, forge *http.Client, api string, backoff, remote time.Duration) *contracts.Connector {
	return newConnectorWith(osFiles(), time.Now, client, forge, api, backoff, remote)
}

func newConnectorWith(files fileOps, clock func() time.Time, client, forge *http.Client, api string, backoff, remote time.Duration) *contracts.Connector {
	guards := newGuardTable(remote)
	probe := forgeProbe{client: forge}
	return contracts.NewConnector(
		Family, kinds(), buildFactory(client, api, backoff, guards, files, clock),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationLs, Help: "mail.op.ls", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params: []contracts.OperationParam{
				mailboxParam(),
				{Name: paramFolder, Help: "mail.param.list_folder", Role: contracts.ParamValue},
				{Name: paramLabel, Help: "mail.param.label", Role: contracts.ParamValue},
				{Name: paramGroup, Help: "mail.param.group", Role: contracts.ParamValue},
			},
			MaxDataBytes: listDataBytes,
		}, list).WithText(listText),
		searchOperation(),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRules, Help: "mail.op.rules", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, rulesList).WithText(rulesText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleSet, Help: "mail.op.rule_set", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleSetParams(),
			MaxDataBytes: listDataBytes,
		}, ruleSet),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleRemove, Help: "mail.op.rule_remove", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleRemove),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRuleTest, Help: "mail.op.rule_test", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       ruleParams(),
			MaxDataBytes: listDataBytes,
		}, ruleTest).WithText(searchText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationRead, Help: "mail.op.read", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: "mail.param.id", Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, read).WithText(readText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationLabels, Help: "mail.op.labels", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, labels).WithText(labelsText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationAliases, Help: "mail.op.aliases", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, aliasList).WithText(aliasesText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationFolders, Help: "mail.op.folders", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, folders).WithText(foldersText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationMark, Help: "mail.op.mark", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params:       []contracts.OperationParam{mailboxParam(), folderParam(), idsParam(), choiceParam(paramTo, "mail.param.to", true)},
			MaxDataBytes: messageDataBytes,
		}, mark),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationLabel, Help: "mail.op.label", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(), idsParam(),
				{Name: paramLabel, Help: "mail.param.label", Role: contracts.ParamValue, Required: true},
				choiceParam(paramAction, "mail.param.action", true),
			},
			MaxDataBytes: messageDataBytes,
		}, labelEditOp),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationMove, Help: "mail.op.move", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params:       []contracts.OperationParam{mailboxParam(), folderParam(), idsParam(), choiceParam(paramTo, "mail.param.to", true)},
			MaxDataBytes: messageDataBytes,
		}, move),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSnooze, Help: "mail.op.snooze", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(), idsParam(),
				{Name: paramUntil, Help: "mail.param.until", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, snooze),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDraft, Help: "mail.op.draft", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue},
				{Name: paramReply, Help: "mail.param.reply", Role: contracts.ParamValue},
				{Name: paramAll, Help: "mail.param.all", Role: contracts.ParamValue},
				{Name: paramFrom, Help: "mail.param.from", Role: contracts.ParamValue},
				{Name: paramRecipients, Help: "mail.param.recipients", Role: contracts.ParamValue},
				{Name: paramCc, Help: "mail.param.cc", Role: contracts.ParamValue},
				{Name: paramBcc, Help: "mail.param.bcc", Role: contracts.ParamValue},
				{Name: paramSubject, Help: "mail.param.subject", Role: contracts.ParamValue},
				{Name: paramBody, Help: "mail.param.body", Role: contracts.ParamValue},
			},
			MaxDataBytes: listDataBytes,
		}, draftWrite),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDrafts, Help: "mail.op.drafts", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: draftListBytes,
		}, drafts).WithText(draftsText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDraftRead, Help: "mail.op.draft_read", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: listDataBytes,
		}, draftRead).WithText(draftText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationAttach, Help: "mail.op.attach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: contracts.ParamValue, Required: true},
				{Name: paramFile, Help: "mail.param.file", Role: contracts.ParamLocalSource, Required: true},
			},
			MaxBytes: maxAttachmentBytes, MaxDataBytes: listDataBytes,
		}, attach),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDetach, Help: "mail.op.detach", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAttachmentName, Help: "mail.param.attachment_name", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: listDataBytes,
		}, detach),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationDiscard, Help: "mail.op.discard", Resource: resourceMailbox, Effect: contracts.EffectWrite,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, discard((*account).draftStore)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationCheck, Help: "mail.op.check", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, check(probe)).WithText(checkText),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSend, Help: "mail.op.send", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, send(probe)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationSchedule, Help: "mail.op.schedule", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params: []contracts.OperationParam{
				mailboxParam(), folderParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramUntil, Help: "mail.param.schedule_until", Role: contracts.ParamValue, Required: true},
				acceptParam(),
			},
			MaxDataBytes: messageDataBytes,
		}, schedule(probe)),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationCancel, Help: "mail.op.cancel", Resource: resourceMailbox, Effect: contracts.EffectSend,
			Params:       []contracts.OperationParam{mailboxParam(), {Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, cancel),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationResolve, Help: "mail.op.resolve", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params: []contracts.OperationParam{
				mailboxParam(),
				{Name: paramID, Help: helpDraftID, Role: contracts.ParamValue, Required: true},
				{Name: paramAs, Help: "mail.param.as", Role: contracts.ParamValue, Required: true},
			},
			MaxDataBytes: messageDataBytes,
		}, resolve),
		contracts.NewOperation(contracts.OperationSpec{
			Name: operationOutbox, Help: "mail.op.outbox", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []contracts.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, outbox).WithText(outboxText),
		followupOperation(),
		followupsOperation(),
	).WithHooks(contracts.ConnectorHooks{
		Holds:       holds,
		Forget:      forget,
		Sync:        syncMailbox(client, api, backoff, guards, files, clock),
		SyncEvery:   SyncEvery,
		Notify:      notifyOperator(guards),
		NotifyEvery: SyncEvery,
		Acknowledge: acknowledgeOperator(guards),
		Peer:        newMetadataSearch(api, client, backoff).peer,
	})
}

func mailboxParam() contracts.OperationParam {
	return contracts.OperationParam{Name: paramMailbox, Help: "mail.param.mailbox", Role: contracts.ParamTarget, Required: true}
}

func folderParam() contracts.OperationParam {
	return contracts.OperationParam{Name: paramFolder, Help: "mail.param.folder", Role: contracts.ParamScopedPath, Required: true}
}

func idsParam() contracts.OperationParam {
	return contracts.OperationParam{Name: paramIDs, Help: "mail.param.ids", Role: contracts.ParamValue, Required: true}
}

func choiceParam(name, help string, required bool) contracts.OperationParam {
	return contracts.OperationParam{Name: name, Help: help, Role: contracts.ParamValue, Required: required}
}

func acceptParam() contracts.OperationParam {
	return contracts.OperationParam{Name: paramAccept, Help: "mail.param.accept", Role: contracts.ParamValue, OperatorOnly: true}
}

func kinds() []contracts.ConnectorKind {
	return []contracts.ConnectorKind{
		imapKind(),
		{
			Name: kindGmail, Help: "mail.kind.gmail", SignIn: contracts.SignInOAuth,
			OAuth: contracts.OAuthEndpoint{
				AuthURL:         googleAuthURL,
				TokenURL:        googleExchangeURL,
				ClientIDSetting: settingClientID,
				Scopes:          []string{gmailModifyScope},
			},
			Settings: []contracts.ConnectorSetting{
				{Key: settingClientID, Help: "mail.setting.client_id", Required: true},
				{Key: settingExclude, Help: "mail.setting.exclude"},
				{Key: settingFollowup, Help: "mail.setting.followup"},
			},
		},
	}
}

func buildFactory(client *http.Client, api string, backoff time.Duration, guards *guardTable, files fileOps, clock func() time.Time) contracts.ConnectorFactory[*account] {
	return func(_ context.Context, config contracts.ConnectorConfig, secrets contracts.ConnectorSecrets) (*account, error) {
		return newAccount(config, api, client, backoff, secrets, guards, files, clock)
	}
}

func checkGroup(mailbox *account, group string, grouped bool) error {
	if !grouped {
		return nil
	}
	_, err := ruleNamed(mailbox, group)
	return err
}

func list(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	folder, given := call.Value(paramFolder)
	if !given {
		folder = defaultFolder
	}
	layout, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if !layout.known(folder) {
		return contracts.OperationOutput{}, ErrUnknownFolder
	}
	messages, err := mailbox.visible()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	wanted, filtered := call.Value(paramLabel)
	group, grouped := call.Value(paramGroup)
	if groupErr := checkGroup(mailbox, group, grouped); groupErr != nil {
		return contracts.OperationOutput{}, groupErr
	}
	summaries := make([]summary, 0, len(messages))
	for index := range messages {
		if !layout.in(messages[index], folder) {
			continue
		}
		if filtered && !messages[index].hasLabel(layout.names, wanted) {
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
	return contracts.OperationOutput{Data: summaries, Meta: listing{Truncated: truncated}}, nil
}

func read(_ context.Context, mailbox *account, call contracts.OperationCall) (contracts.OperationOutput, error) {
	id, _ := call.Value(paramID)
	message, err := mailbox.message(id)
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	layout, err := mailbox.placement()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	return contracts.OperationOutput{Data: full(message, layout)}, nil
}

func labels(_ context.Context, mailbox *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	found, err := mailbox.labelList()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if found == nil {
		found = []Label{}
	}
	return contracts.OperationOutput{Data: found}, nil
}

func holds(_ context.Context, dir string, instance contracts.ConnectorName) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, instance.String()))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func forget(_ context.Context, config contracts.ConnectorConfig) error {
	if config.Dir == "" {
		return nil
	}
	return os.RemoveAll(filepath.Join(config.Dir, config.Instance.String()))
}

func syncMailbox(client *http.Client, api string, backoff time.Duration, guards *guardTable, files fileOps, clock func() time.Time) func(context.Context, contracts.ConnectorConfig, contracts.ConnectorSecrets) error {
	return func(ctx context.Context, config contracts.ConnectorConfig, secrets contracts.ConnectorSecrets) error {
		mailbox, err := newAccount(config, api, client, backoff, secrets, guards, files, clock)
		if err != nil {
			return err
		}
		return mailbox.sync(ctx)
	}
}
