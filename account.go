package mail

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const httpTimeout = 60 * time.Second

type account struct {
	root       string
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
		root:       filepath.Join(config.Dir, config.Instance.String()),
		exclusions: excluded,
		api:        api,
		http:       client,
	}, nil
}

func defaultClient() *http.Client {
	return &http.Client{Timeout: httpTimeout}
}

func (a *account) visible() ([]Message, error) {
	lib, err := openLibrary(a.root)
	if err != nil {
		return nil, err
	}
	var kept []Message
	messages := lib.list()
	for index := range messages {
		if !a.exclusions.excludesMessage(messages[index]) {
			kept = append(kept, messages[index])
		}
	}
	return kept, nil
}

func (a *account) message(identifier string) (Message, error) {
	lib, err := openLibrary(a.root)
	if err != nil {
		return Message{}, err
	}
	message, err := lib.get(identifier)
	if err != nil {
		return Message{}, err
	}
	if a.exclusions.excludesMessage(message) {
		return Message{}, ErrNoMessage
	}
	return message, nil
}

func (a *account) labelList() ([]Label, error) {
	lib, err := openLibrary(a.root)
	if err != nil {
		return nil, err
	}
	return lib.labels()
}

func (a *account) labelNames() (map[string]string, error) {
	lib, err := openLibrary(a.root)
	if err != nil {
		return nil, err
	}
	labels, err := lib.labels()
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
	if _, err := os.Stat(a.root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lib, err := openLibrary(a.root)
	if err != nil {
		return err
	}
	if err := lib.prepare(); err != nil {
		return err
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: defaultBackoff}
	pass, err := newGmailSync(lib, a.exclusions, client)
	if err != nil {
		return errors.Join(err, lib.flush())
	}
	err = pass.run(ctx)
	if err == nil {
		err = lib.dropWhere(a.exclusions.excludesMessage)
	}
	if err == nil {
		err = lib.evict(maxStoredMessages)
	}
	return errors.Join(err, lib.flush())
}
