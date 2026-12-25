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
	root        string
	capacity    int
	exclusions  exclusions
	api         string
	http        *http.Client
	backoff     time.Duration
	secrets     contracts.ConnectorSecrets
	guards      *guardTable
	files       fileOps
	clock       func() time.Time
	followDelay time.Duration
}

func (a *account) draftStore() *library {
	return newLibrary(a.root, a.files)
}

func (a *account) openLibrary() (*library, error) {
	return openLibraryWith(a.root, a.files)
}

func newAccount(config contracts.ConnectorConfig, api string, client *http.Client, backoff time.Duration, secrets contracts.ConnectorSecrets, guards *guardTable, files fileOps, clock func() time.Time) (*account, error) {
	if config.Dir == "" {
		return nil, ErrNoStateDir
	}
	excluded, err := parseExclusions(config.Settings.Get(settingExclude))
	if err != nil {
		return nil, err
	}
	followDelay, err := followupSetting(config.Settings.Get(settingFollowup))
	if err != nil {
		return nil, err
	}
	return &account{
		root:        filepath.Join(config.Dir, config.Instance.String()),
		capacity:    maxStoredMessages,
		exclusions:  excluded,
		api:         api,
		http:        client,
		backoff:     backoff,
		secrets:     secrets,
		guards:      guards,
		files:       files,
		clock:       clock,
		followDelay: followDelay,
	}, nil
}

func (a *account) accessToken(ctx context.Context) (string, error) {
	if a.secrets == nil {
		return "", ErrSignInExpired
	}
	secret, err := a.secrets.Secret(ctx, contracts.ConnectorAccessToken)
	if err != nil {
		return "", err
	}
	return secret.Reveal(), nil
}

func defaultClient() *http.Client {
	return &http.Client{Timeout: httpTimeout}
}

func (a *account) visible() ([]Message, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return nil, err
	}
	return a.exclusions.keep(lib.list()), nil
}

func (a *account) message(identifier string) (Message, error) {
	lib, err := a.openLibrary()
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
	lib, err := a.openLibrary()
	if err != nil {
		return nil, err
	}
	return lib.labels()
}

func (a *account) sync(ctx context.Context) error {
	if _, err := os.Stat(a.root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	guard := a.guards.of(a.root)
	release, err := guard.enterPass(ctx)
	if err != nil {
		return err
	}
	defer release()
	store := a.draftStore()
	var departErr error
	depart := func() {
		departErr = errors.Join(departErr, guard.reportDeparture(a.departDue(ctx, store, guard), time.Now()))
	}
	depart()
	if !guard.remoteDue(time.Now()) {
		return departErr
	}
	lib, err := a.openLibrary()
	if err != nil {
		return errors.Join(departErr, err)
	}
	if err := lib.prepare(); err != nil {
		return errors.Join(departErr, err)
	}
	started := guard.now()
	passStarted := a.clock()
	complete, passErr := a.pass(ctx, lib, depart)
	report := &syncReport{started: passStarted, failed: passErr != nil || !complete}
	followErr := a.followUp(guard, a.clock(), report)
	return errors.Join(departErr, passErr, followErr, a.tidy(guard, lib, started))
}

func (a *account) pass(ctx context.Context, lib *library, between func()) (bool, error) {
	token, err := a.accessToken(ctx)
	if err != nil {
		return false, err
	}
	client := gmailClient{base: a.api, http: a.http, token: token, backoff: a.backoff}
	gmailPass, err := newGmailSync(lib, a.exclusions, client, a.guards.of(a.root))
	if err != nil {
		return false, err
	}
	gmailPass.between = between
	gmailPass.clock = a.clock
	err = gmailPass.run(ctx)
	return !gmailPass.partial, err
}

func (a *account) tidy(guard *mailboxGuard, lib *library, started uint64) error {
	return guard.hold(func() error {
		changedByOperator := guard.sequence != started
		current := lib
		if changedByOperator {
			fresh, err := a.openLibrary()
			if err != nil {
				return err
			}
			current = fresh
		}
		localErr := errors.Join(current.dropWhere(a.exclusions.excludesMessage), a.evict(current))
		return errors.Join(localErr, a.closePass(current, changedByOperator))
	})
}

func (a *account) evict(lib *library) error {
	dates, err := lib.snoozeDates()
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	followed, err := a.followProtected(lib)
	if errors.Is(err, ErrFollowupsUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	return lib.evict(a.capacity, mergeProtected(dates, followed))
}

func (a *account) closePass(lib *library, changedByOperator bool) error {
	if changedByOperator {
		return lib.dropIndex()
	}
	return lib.flush()
}
