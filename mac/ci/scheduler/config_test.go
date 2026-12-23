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
		Slots:                2,
		Profiles:             map[string]bool{"ios": true},
		Images:               map[string]string{"ios": "cut-ci"},
		AllowRepositoryScope: true,
		Entries: []Entry{{
			Name: "cut", Owner: "cut-watch", Repo: "cut",
			Scope: ScopeOrganization, Group: "cut-mac", Label: "cut-mac",
			Profile: "ios", Priority: 10, MaxSlots: 1, Docker: true,
		}, {
			Name: "pillar", Owner: "ky1ejs", Repo: "pillar",
			Scope: ScopeRepository, Label: "pillar-mac",
			Profile: "ios", Priority: 5, MaxSlots: 1,
			Public: true, AllowPublicRepositories: true, Docker: false,
		}},
	}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("loaded\n%+v\nwant\n%+v", c, want)
	}
}

func TestParseConfigRefusesWhatTheFileDoesNotHave(t *testing.T) {
	entry := `"owner": "ky1ejs", "repo": "orca", "scope": %s, "group": %s,
		"label": "orca", "profile": "ios", "priority": 0, "maxSlots": 1, "public": false,
		"allowPublicRepositories": false, "caches": [], "services": null`
	file := func(e string) string {
		return `{"slots": 2, "profiles": {"ios": {"image": "cut-ci"}},
			"repositories": {"orca": {` + e + `}}}`
	}
	// The same, with allowRepositoryScope true, as settings.nix writes it
	// once Kyle sets it.
	allowed := func(e string) string {
		return strings.Replace(file(e), `{"slots": 2,`, `{"slots": 2, "allowRepositoryScope": true,`, 1)
	}
	sprintf := func(scope, group string) string {
		return strings.NewReplacer("%s, \"group\": %s", scope+`, "group": `+group).Replace(entry)
	}
	cases := []struct {
		name, json, want string
	}{
		{"a key the file never carries", file(sprintf(`"organization"`, `"g"`) + `, "disabled": true`), `unknown field "disabled"`},
		// One App, whose key only the key holder holds: no entry names one
		// (Orca HOMELAB-D9), and the file no longer carries it.
		{"an entry's app, which the file no longer carries", file(sprintf(`"organization"`, `"g"`) + `, "app": "ci-der"`), `unknown field "app"`},
		{"a repository-scope entry", file(sprintf(`"repository"`, `null`)), "needs allowRepositoryScope"},
		{"a repository-scope entry, allowRepositoryScope false", strings.Replace(allowed(sprintf(`"repository"`, `null`)), `"allowRepositoryScope": true`, `"allowRepositoryScope": false`, 1), "needs allowRepositoryScope"},
		{"allowRepositoryScope that is not a boolean", strings.Replace(allowed(sprintf(`"organization"`, `"g"`)), `"allowRepositoryScope": true`, `"allowRepositoryScope": "true"`, 1), "cannot unmarshal string"},
		// The two deployed repositories, whatever allowRepositoryScope says.
		{"ky1ejs/homelab at repository scope, allowRepositoryScope true", strings.Replace(allowed(sprintf(`"repository"`, `null`)), `"repo": "orca"`, `"repo": "homelab"`, 1), "homelab is deployed as root and is never served"},
		{"kylejs-macOS-bootstrap at repository scope, allowRepositoryScope true, in another case", strings.Replace(allowed(sprintf(`"repository"`, `null`)), `"repo": "orca"`, `"repo": "KYLEJS-macos-bootstrap"`, 1), "KYLEJS-macos-bootstrap is deployed as root and is never served"},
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
	// The scheduler serves a repository-scope entry once the file allows
	// it, and takes its scope and its lack of a group from the file.
	t.Run("a repository-scope entry loads with allowRepositoryScope", func(t *testing.T) {
		c, err := ParseConfig(strings.NewReader(allowed(sprintf(`"repository"`, `null`))))
		if err != nil || !c.AllowRepositoryScope || len(c.Entries) != 1 {
			t.Fatalf("%+v %v", c, err)
		}
		e := c.Entries[0]
		if e.Scope != ScopeRepository || e.Group != "" || e.target() != (Target{Owner: "ky1ejs", Repo: "orca"}) {
			t.Fatalf("entry %+v, target %+v", e, e.target())
		}
		if e.installation() != (Installation{App: "ci-der", Owner: "ky1ejs"}) {
			t.Fatalf("installation %+v, want ci-der's on ky1ejs", e.installation())
		}
	})
	t.Run("an organization entry without services loads", func(t *testing.T) {
		c, err := ParseConfig(strings.NewReader(file(sprintf(`"organization"`, `"g"`))))
		if err != nil || len(c.Entries) != 1 || c.Entries[0].Docker {
			t.Fatalf("%+v %v", c, err)
		}
	})
}
