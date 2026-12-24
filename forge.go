package mail

import (
	"context"
	"net/http"
	"time"
)

const forgeTimeout = 5 * time.Second

type repoVisibility int

const (
	repoPublic repoVisibility = iota
	repoPrivate
	repoUnverified
)

type forgeRepo struct {
	Host  string
	Owner string
	Name  string
}

func (r forgeRepo) String() string {
	return r.Owner + "/" + r.Name
}

func (r forgeRepo) url() string {
	return "https://" + r.Host + "/" + r.Owner + "/" + r.Name
}

type forgeProbe struct {
	client *http.Client
}

func defaultForgeClient() *http.Client {
	return &http.Client{
		Timeout: forgeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (p forgeProbe) visibility(ctx context.Context, repo forgeRepo) repoVisibility {
	ctx, cancel := context.WithTimeout(ctx, forgeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, repo.url(), http.NoBody)
	if err != nil {
		return repoUnverified
	}
	response, err := p.client.Do(request)
	if err != nil {
		return repoUnverified
	}
	status := response.StatusCode
	if err := response.Body.Close(); err != nil {
		return repoUnverified
	}
	return statusVisibility(status)
}

func statusVisibility(status int) repoVisibility {
	switch status {
	case http.StatusOK:
		return repoPublic
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return repoPrivate
	}
	return repoUnverified
}
