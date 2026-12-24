package mail

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const forgeTimeout = 5 * time.Second

func signInPaths() []string {
	return []string{"/users/sign_in", "/user/login", "/login"}
}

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
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, repo.url(), http.NoBody)
	if err != nil {
		return repoUnverified
	}
	response, err := p.client.Do(request)
	if err != nil {
		return repoUnverified
	}
	status, location := response.StatusCode, response.Header.Get("Location")
	if err := response.Body.Close(); err != nil {
		return repoUnverified
	}
	return statusVisibility(status, location, repo)
}

func statusVisibility(status int, location string, repo forgeRepo) repoVisibility {
	switch status {
	case http.StatusOK:
		return repoPublic
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return repoPrivate
	}
	if status >= http.StatusMultipleChoices && status < http.StatusBadRequest && redirectsToSignIn(location, repo) {
		return repoPrivate
	}
	return repoUnverified
}

func redirectsToSignIn(location string, repo forgeRepo) bool {
	base, err := url.Parse(repo.url())
	if err != nil {
		return false
	}
	target, err := url.Parse(location)
	if err != nil {
		return false
	}
	resolved := base.ResolveReference(target)
	if !strings.EqualFold(resolved.Host, repo.Host) {
		return false
	}
	for _, path := range signInPaths() {
		if strings.HasPrefix(resolved.Path, path) {
			return true
		}
	}
	return false
}
