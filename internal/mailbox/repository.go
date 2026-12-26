package mailbox

import (
	"regexp"
	"slices"
	"strings"
)

const (
	gitlabHost   = "gitlab.com"
	ownerAndName = 2
)

var repositoryLink = regexp.MustCompile(`(?i)https?://(?:www\.)?(github\.com|gitlab\.com|codeberg\.org)((?:/[A-Za-z0-9_.-]+)+)`)

// Repository is a repository of a forge, named by its host, its owner path and its name.
type Repository struct {
	Host  string
	Owner string
	Name  string
}

func (r Repository) String() string {
	return r.Host + "/" + r.Owner + "/" + r.Name
}

// LinkedRepositories returns the distinct repositories a draft links to in its subject or its unquoted body.
func LinkedRepositories(draft Draft) []Repository {
	var found []Repository
	for _, text := range []string{draft.Subject, unquotedLines(draft.Body)} {
		for _, match := range repositoryLink.FindAllStringSubmatch(text, -1) {
			repo, ok := repositoryAt(strings.ToLower(match[1]), match[2])
			if ok && !slices.ContainsFunc(found, func(known Repository) bool { return sameRepository(known, repo) }) {
				found = append(found, repo)
			}
		}
	}
	return found
}

func reservedOwners() []string {
	return []string{"settings", "orgs", "features", "marketplace", "topics", "sponsors", "notifications", "login", "explore", "-"}
}

func sameRepository(known, repo Repository) bool {
	return known.Host == repo.Host && strings.EqualFold(known.Owner, repo.Owner) && strings.EqualFold(known.Name, repo.Name)
}

func repositoryAt(host, path string) (Repository, bool) {
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if host == gitlabHost {
		if cut := slices.Index(segments, "-"); cut >= 0 {
			segments = segments[:cut]
		}
	} else {
		segments = segments[:min(ownerAndName, len(segments))]
	}
	if len(segments) < ownerAndName {
		return Repository{}, false
	}
	for index := range segments {
		segments[index] = cleanSegment(segments[index])
		if !validSegment(segments[index]) {
			return Repository{}, false
		}
	}
	if slices.ContainsFunc(reservedOwners(), func(owner string) bool { return strings.EqualFold(owner, segments[0]) }) {
		return Repository{}, false
	}
	last := len(segments) - 1
	return Repository{Host: host, Owner: strings.Join(segments[:last], "/"), Name: segments[last]}, true
}

func cleanSegment(segment string) string {
	return strings.TrimRight(strings.TrimSuffix(strings.TrimRight(segment, "."), ".git"), ".")
}

func validSegment(segment string) bool {
	return segment != "" && segment != "." && segment != ".."
}
