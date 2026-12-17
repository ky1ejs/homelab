package scheduler

import (
	"reflect"
	"strings"
	"testing"
)

// The repositories file mac/ci/test-config checks against what
// mac/ci/repositories.nix writes. Loading that very file here ties the two
// formats together: a key added or renamed on either side fails a test.
const repositoriesFile = "../testdata/repositories.json"

func TestLoadConfigReadsTheNixRepositoriesFile(t *testing.T) {
	c, err := LoadConfig(repositoriesFile)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Scheduler: false,
		Slots:     2,
		Profiles:  map[string]bool{"ios": true},
		Images:    map[string]string{"ios": "cut-ci"},
		Entries: []Entry{{
			Name: "cut", Owner: "cut-watch", Repo: "cut", App: "cut-mac-runners",
			Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac",
			Profile: "ios", Priority: 10, MaxSlots: 1, Docker: true,
		}},
	}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("loaded\n%+v\nwant\n%+v", c, want)
	}
}

func TestParseConfigRefusesWhatTheFileDoesNotHave(t *testing.T) {
	entry := `"owner": "ky1ejs", "repo": "orca", "app": "a", "scope": %s, "group": %s,
		"label": "orca", "profile": "ios", "priority": 0, "maxSlots": 1, "public": false,
		"allowPublicRepositories": false, "caches": [], "services": null`
	file := func(e string) string {
		return `{"scheduler": false, "slots": 2, "profiles": {"ios": {"image": "cut-ci"}},
			"repositories": {"orca": {` + e + `}}}`
	}
	sprintf := func(scope, group string) string {
		return strings.NewReplacer("%s, \"group\": %s", scope+`, "group": `+group).Replace(entry)
	}
	cases := []struct {
		name, json, want string
	}{
		{"a key the file never carries", file(sprintf(`"organization"`, `"g"`) + `, "disabled": true`), `unknown field "disabled"`},
		{"allowRepositoryScope, which the file leaves out", `{"scheduler": false, "slots": 2, "profiles": {}, "repositories": {}, "allowRepositoryScope": true}`, `unknown field "allowRepositoryScope"`},
		{"a repository-scope entry", file(sprintf(`"repository"`, `null`)), "needs allowRepositoryScope"},
		{"a profile not in profiles", strings.Replace(file(sprintf(`"organization"`, `"g"`)), `"profile": "ios"`, `"profile": "macos"`, 1), `profile "macos" is not in profiles`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseConfig(strings.NewReader(c.json))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v, want an error with %q", err, c.want)
			}
		})
	}
	t.Run("an entry with its own job limit loads", func(t *testing.T) {
		c, err := ParseConfig(strings.NewReader(file(sprintf(`"organization"`, `"g"`) + `, "maxJobSeconds": 3600`)))
		if err != nil || len(c.Entries) != 1 {
			t.Fatalf("%+v %v", c, err)
		}
	})
	t.Run("an organization entry without services loads", func(t *testing.T) {
		c, err := ParseConfig(strings.NewReader(file(sprintf(`"organization"`, `"g"`))))
		if err != nil || len(c.Entries) != 1 || c.Entries[0].Docker {
			t.Fatalf("%+v %v", c, err)
		}
	})
}
