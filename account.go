package mail

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const httpTimeout = 60 * time.Second

type account struct {
	root        string
	capacity    int
	exclusions  mailbox.Exclusions
	secrets     connector.Secrets
	guards      *guardTable
	files       disk.Files
	clock       func() time.Time
	followDelay time.Duration
	provider    provider
	courier     courier
	calendar    contracts.ConnectorName
	drive       contracts.ConnectorName
	peers       connector.PeerResolver
}

func (a *account) draftStore() *library {
	return newLibrary(a.root, a.files)
}

func (a *account) openLibrary() (*library, error) {
	return openLibraryWith(a.root, a.files)
}

func newAccount(config connector.Config, api string, client *http.Client, backoff time.Duration, secrets connector.Secrets, guards *guardTable, files disk.Files, clock func() time.Time) (*account, error) {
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
	calendar, err := parseCalendar(config.Settings.Get(settingCalendar))
	if err != nil {
		return nil, err
	}
	drive, err := parseDrive(config.Settings.Get(settingDrive))
	if err != nil {
		return nil, err
	}
	root := filepath.Join(config.Dir, config.Instance.String())
	chosen, err := providerFor(config, providerDeps{
		root:       root,
		exclusions: excluded,
		guards:     guards,
		clock:      clock,
		examinable: maxStoredMessages,
		secrets:    secrets,
		courier:    gmailCourier{api: api, http: client, backoff: backoff, secrets: secrets},
	})
	if err != nil {
		return nil, err
	}
	return &account{
		root:        root,
		capacity:    maxStoredMessages,
		exclusions:  excluded,
		secrets:     secrets,
		guards:      guards,
		files:       files,
		clock:       clock,
		followDelay: followDelay,
		provider:    chosen,
		courier:     chosen.courier(),
		calendar:    calendar,
		drive:       drive,
		peers:       config.Peers,
	}, nil
}

func (a *account) accessToken(ctx context.Context) (string, error) {
	return accessTokenFrom(ctx, a.secrets)
}

func accessTokenFrom(ctx context.Context, secrets connector.Secrets) (string, error) {
	if secrets == nil {
		return "", ErrSignInExpired
	}
	secret, err := secrets.Secret(ctx, connector.AccessToken)
	if err != nil {
		return "", err
	}
	return secret.Reveal(), nil
}

func defaultClient() *http.Client {
	return &http.Client{Timeout: httpTimeout}
}

func (a *account) visible() ([]mailbox.Message, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return nil, err
	}
	return a.visibleIn(lib), nil
}

func (a *account) visibleIn(lib *library) []mailbox.Message {
	return a.exclusions.Keep(lib.List())
}

func (a *account) message(identifier string) (mailbox.Message, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return mailbox.Message{}, err
	}
	message, err := lib.Get(identifier)
	if err != nil {
		return mailbox.Message{}, err
	}
	if a.exclusions.ExcludesMessage(message) {
		return mailbox.Message{}, ErrNoMessage
	}
	return message, nil
}

func (a *account) labelList() ([]mailbox.Label, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return nil, err
	}
	return lib.Labels()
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
	box := a.outbox()
	var departErr error
	depart := func() {
		departErr = errors.Join(departErr, guard.reportDeparture(box.departDue(ctx), time.Now()))
	}
	depart()
	if !guard.remoteDue(time.Now()) {
		return departErr
	}
	lib, err := a.openLibrary()
	if err != nil {
		return errors.Join(departErr, err)
	}
	if err := lib.Prepare(); err != nil {
		return errors.Join(departErr, err)
	}
	erasure := guard.hold(func() error {
		return errors.Join(a.eraseExcludedDigests(lib), a.eraseExcludedLinks(lib), a.eraseExcludedDays(lib), a.eraseExcludedTriage(lib), a.eraseExcludedMembers(lib), a.eraseExcludedDeposits(guard, lib))
	})
	if err := guard.hold(lib.forgetLastSync); err != nil {
		return errors.Join(departErr, erasure, err)
	}
	started := guard.now()
	passStarted := a.clock()
	complete, passErr := a.pass(ctx, lib, depart)
	depositErr := a.depositFiles(ctx, lib, guard)
	report := &syncReport{started: passStarted, failed: passErr != nil || !complete}
	followErr := a.followUp(guard, a.clock(), report)
	return errors.Join(departErr, erasure, passErr, depositErr, followErr, a.tidy(guard, lib, started))
}

func (a *account) pass(ctx context.Context, lib *library, between func()) (bool, error) {
	return a.provider.pass(ctx, lib, between)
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
		localErr := errors.Join(current.DropWhere(a.exclusions.ExcludesMessage), a.evict(current))
		return errors.Join(localErr, a.closePass(current, changedByOperator))
	})
}

func (a *account) evict(lib *library) error {
	snoozes, err := lib.Snoozes()
	if errors.Is(err, ErrSnoozesUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	followed, err := a.followProtected(lib)
	if errors.Is(err, ErrFollowupsUnreadable) || errors.Is(err, ErrIMAPState) {
		return nil
	}
	if err != nil {
		return err
	}
	protected := snoozes.Protected()
	maps.Copy(protected, followed)
	links, err := lib.Links()
	if errors.Is(err, ErrLinksUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, link := range links {
		protected.Protect(link.Message)
	}
	deposits, err := lib.Deposits()
	if errors.Is(err, ErrDepositsUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	protected.Protect(deposits.Protected()...)
	owed, err := a.owedReplies(lib)
	if errors.Is(err, ErrTriageUnreadable) {
		return nil
	}
	if err != nil {
		return err
	}
	for index := range owed {
		protected.Protect(owed[index].Message.ID)
	}
	return lib.evict(a.capacity, protected)
}

func (a *account) closePass(lib *library, changedByOperator bool) error {
	if changedByOperator {
		return lib.dropIndex()
	}
	return lib.Flush()
}
