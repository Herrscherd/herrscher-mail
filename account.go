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
	backoff    time.Duration
	secrets    contracts.ConnectorSecrets
}

func newAccount(config contracts.ConnectorConfig, api string, client *http.Client, backoff time.Duration, secrets contracts.ConnectorSecrets) (*account, error) {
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
		backoff:    backoff,
		secrets:    secrets,
	}, nil
}

func (a *account) accessToken(ctx context.Context) (string, error) {
	if a.secrets == nil {
		return "", errors.Join(contracts.ErrConnectorUnsent, ErrSignInExpired)
	}
	secret, err := a.secrets.Secret(ctx, contracts.ConnectorAccessToken)
	if err != nil {
		return "", errors.Join(contracts.ErrConnectorUnsent, err)
	}
	return secret.Reveal(), nil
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
	err = lib.prepare()
	if err != nil {
		return err
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	pass, err := newGmailSync(lib, a.exclusions, client)
	if err != nil {
		return errors.Join(err, lib.flush())
	}
	guard := guardOf(a.root)
	started := guard.now()
	passErr := pass.run(ctx)
	localErr := errors.Join(lib.dropWhere(a.exclusions.excludesMessage), lib.evict(maxStoredMessages))
	return errors.Join(passErr, localErr, a.closePass(lib, guard.now() != started))
}

func (a *account) closePass(lib *library, changedByOperator bool) error {
	if changedByOperator {
		return lib.dropIndex()
	}
	return lib.flush()
}
