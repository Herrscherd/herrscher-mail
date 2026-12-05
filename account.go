package mail

import (
	"context"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	refreshPerSync = 100
	fetchPerSync   = 100
	httpTimeout    = 60 * time.Second
)

type account struct {
	store      store
	exclusions exclusions
	api        string
	http       *http.Client
}

func newAccount(config contracts.ConnectorConfig, api string, client *http.Client) (*account, error) {
	if config.Dir == "" {
		return nil, ErrNoStateDir
	}
	excluded, err := parseExclusions(config.Settings.Get(settingExclude))
	if err != nil {
		return nil, err
	}
	return &account{
		store:      store{root: filepath.Join(config.Dir, config.Instance.String())},
		exclusions: excluded,
		api:        api,
		http:       client,
	}, nil
}

func defaultClient() *http.Client {
	return &http.Client{Timeout: httpTimeout}
}

func (a *account) visible() ([]Message, error) {
	messages, err := a.store.messages()
	if err != nil {
		return nil, err
	}
	kept := messages[:0]
	for index := range messages {
		if !a.exclusions.excludesMessage(messages[index]) {
			kept = append(kept, messages[index])
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Date.After(kept[j].Date) })
	return kept, nil
}

func (a *account) labelNames() (map[string]string, error) {
	labels, err := a.store.labels()
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(labels))
	for _, item := range labels {
		names[item.ID] = item.Name
	}
	return names, nil
}

func (a *account) sync(ctx context.Context, token string) error {
	if err := a.store.ensure(); err != nil {
		return err
	}
	client := gmailClient{base: a.api, http: a.http, token: token}
	if err := a.syncLabels(ctx, client); err != nil {
		return err
	}
	identifiers, err := client.messageIDs(ctx, maxStoredMessage)
	if err != nil {
		return err
	}
	if err := a.fetch(ctx, client, identifiers); err != nil {
		return err
	}
	if err := a.dropExcluded(); err != nil {
		return err
	}
	return a.store.keepNewest(maxStoredMessage)
}

func (a *account) syncLabels(ctx context.Context, client gmailClient) error {
	labels, err := client.labels(ctx)
	if err != nil {
		return err
	}
	return a.store.saveJSON(labelsFile, labels)
}

func (a *account) fetch(ctx context.Context, client gmailClient, identifiers []string) error {
	known, err := a.knownIDs()
	if err != nil {
		return err
	}
	fetched, refreshed := 0, 0
	for _, identifier := range identifiers {
		if known[identifier] {
			if refreshed == refreshPerSync {
				continue
			}
			refreshed++
			if err := a.refreshLabels(ctx, client, identifier); err != nil {
				return err
			}
			continue
		}
		if fetched == fetchPerSync {
			break
		}
		fetched++
		if err := a.fetchNew(ctx, client, identifier); err != nil {
			return err
		}
	}
	return nil
}

func (a *account) knownIDs() (map[string]bool, error) {
	messages, err := a.store.messages()
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(messages))
	for index := range messages {
		known[messages[index].ID] = true
	}
	return known, nil
}

func (a *account) refreshLabels(ctx context.Context, client gmailClient, identifier string) error {
	current, err := client.metadata(ctx, identifier)
	if err != nil {
		return err
	}
	stored, err := a.store.loadMessage(identifier)
	if err != nil {
		return err
	}
	stored.LabelIDs = current.LabelIDs
	return a.store.saveMessage(stored)
}

func (a *account) fetchNew(ctx context.Context, client gmailClient, identifier string) error {
	metadata, err := client.metadata(ctx, identifier)
	if err != nil {
		return err
	}
	if a.exclusions.excludes(metadata.headerValue(headerFrom), metadata.headerValue(headerTo), metadata.headerValue(headerCc)) {
		return nil
	}
	full, err := client.full(ctx, identifier)
	if err != nil {
		return err
	}
	return a.store.saveMessage(newMessage(full))
}

func (a *account) dropExcluded() error {
	messages, err := a.store.messages()
	if err != nil {
		return err
	}
	for index := range messages {
		if a.exclusions.excludesMessage(messages[index]) {
			if err := a.store.remove(messages[index].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func newMessage(raw rawMessage) Message {
	body, truncated := clip(raw.plainText(), maxStoredBytes)
	snippet, _ := clip(raw.Snippet, maxSnippetBytes)
	return Message{
		ID:        raw.ID,
		Thread:    raw.ThreadID,
		From:      raw.headerValue(headerFrom),
		To:        raw.headerValue(headerTo),
		Cc:        raw.headerValue(headerCc),
		Subject:   raw.headerValue(headerSubject),
		Date:      raw.date(),
		LabelIDs:  raw.LabelIDs,
		Snippet:   snippet,
		Body:      body,
		Truncated: truncated,
	}
}

func hasLabel(message Message, names map[string]string, wanted string) bool {
	for _, labelID := range message.LabelIDs {
		if strings.EqualFold(labelID, wanted) || strings.EqualFold(names[labelID], wanted) {
			return true
		}
	}
	return false
}
