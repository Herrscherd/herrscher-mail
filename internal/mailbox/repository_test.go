package mailbox

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestEveryLinkedRepositoryIsListed(t *testing.T) {
	var links []string
	for index := range 7 {
		links = append(links, fmt.Sprintf("https://github.com/owner/repo%d", index))
	}
	repos := LinkedRepositories(Draft{Body: strings.Join(links, " ")})
	if len(repos) != 7 {
		t.Errorf("found %d repositories, want all 7 listed so the cap can mark the extra ones", len(repos))
	}
}

func TestTheThreeKnownForgeHostsAreRecognised(t *testing.T) {
	for _, host := range []string{"github.com", "gitlab.com", "codeberg.org"} {
		repos := LinkedRepositories(Draft{Subject: "https://" + host + "/owner/repo"})
		if len(repos) != 1 || repos[0] != (Repository{Host: host, Owner: "owner", Name: "repo"}) {
			t.Errorf("links on %s = %+v", host, repos)
		}
	}
}

func TestLinkSuffixesAndCaseAreCleanedBeforeProbing(t *testing.T) {
	cases := map[string]Repository{
		"https://github.com/a/b.":           {Host: "github.com", Owner: "a", Name: "b"},
		"https://github.com/owner/repo.git": {Host: "github.com", Owner: "owner", Name: "repo"},
		"https://GitHub.com/owner/repo":     {Host: "github.com", Owner: "owner", Name: "repo"},
	}
	for link, want := range cases {
		repos := LinkedRepositories(Draft{Body: "voir " + link})
		if len(repos) != 1 || repos[0] != want {
			t.Errorf("links in %q = %+v, want %+v", link, repos, want)
		}
	}
}

func TestGitlabNestedGroupsAreKeptAndOnlyTheDashRouteIsCut(t *testing.T) {
	cases := map[string][]Repository{
		"https://gitlab.com/group/sub/project/-/tree/main": {{Host: "gitlab.com", Owner: "group/sub", Name: "project"}},
		"https://gitlab.com/group/sub/tree/tools":          {{Host: "gitlab.com", Owner: "group/sub/tree", Name: "tools"}},
		"https://gitlab.com/group/-/settings":              nil,
	}
	for link, want := range cases {
		if repos := LinkedRepositories(Draft{Body: link}); !slices.Equal(repos, want) {
			t.Errorf("repositories in %q = %+v, want %+v", link, repos, want)
		}
	}
}

func TestReservedGithubPagesAreNotRepositories(t *testing.T) {
	for _, link := range []string{"https://github.com/settings/profile", "https://github.com/orgs/acme", "https://github.com/owner"} {
		if repos := LinkedRepositories(Draft{Body: link}); len(repos) != 0 {
			t.Errorf("repositories in %s = %+v, want none", link, repos)
		}
	}
}
