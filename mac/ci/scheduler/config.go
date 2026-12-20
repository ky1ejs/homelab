package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// The repository entries the scheduler serves: DESIGN.md section 8's
// `ci.repositories`, read from the JSON file mac/ci/repositories.nix writes
// into the Nix store (CI_REPOSITORIES). ParseConfig reads that file's shape
// exactly, and refuses a key it does not know, so a change on either side
// fails here rather than being ignored. config_test.go loads
// mac/ci/testdata/repositories.json, the copy mac/ci/test-config checks
// against what Nix writes, so the two cannot drift apart.
//
// The Nix assertions are the first check; Validate repeats the ones this
// package's behaviour rests on, so a bad config stops the scheduler rather
// than serving a repository the record refuses.

// SlotCap is Apple's licence: two macOS VMs at once (docs/mac-studio.md,
// AGENTS.md). No config can raise it.
const SlotCap = 2

// Scope is where an entry's runners register (section 1).
type Scope string

const (
	ScopeOrganization Scope = "organization"
	ScopeRepository   Scope = "repository"
)

// Entry is one repository the slots may serve. Every entry listed in the
// config is served: there is no per-entry switch.
type Entry struct {
	Name     string // the entry's key in `repositories`
	Owner    string
	Repo     string
	Scope    Scope
	Group    string // organisation scope only
	Label    string
	Profile  string
	Priority int
	// MaxSlots caps the entry while another entry has demand (section 7).
	// The file always carries it; 0, from a Config built in code, means the
	// record's default, slots - 1.
	MaxSlots int
	Public   bool
	// AllowPublicRepositories is the per-entry flag only Kyle sets (section
	// 6, decision D2). Without it a run that reports itself public is
	// untrusted, whatever Public says.
	AllowPublicRepositories bool
	// Docker is true when the entry has `services`: a Linux VM with Docker
	// beside each job.
	Docker bool
}

func (e Entry) repo() Repo { return Repo{Owner: e.Owner, Name: e.Repo} }

// appName is the one GitHub App, whose key only the key holder holds (section
// 2, Orca HOMELAB-D9). No entry names an App; an installation keeps this
// name only as its rate-limit bookkeeping's, in the state file's
// rateLimits.
const appName = "ci-der"

func (e Entry) installation() Installation { return Installation{App: appName, Owner: e.Owner} }

func (e Entry) target() Target {
	if e.Scope == ScopeOrganization {
		return Target{Owner: e.Owner, Group: e.Group}
	}
	return Target{Owner: e.Owner, Repo: e.Repo}
}

// Config is what the scheduler reads of section 8's `ci` set.
type Config struct {
	Slots int
	// Profiles are the image profiles' names (section 9).
	Profiles map[string]bool
	// Images are the Tart image of each profile the file carries, by the
	// profile's name: the start's cleanup (vms.go) knows a slot's VMs by
	// them, <image>-<slot>.
	Images map[string]string
	// AllowRepositoryScope is mac/ci/settings.nix's (section 8, D1), which
	// the file carries: a repository-scope entry registers, is read and is
	// cleaned up through the key holder (section 1, Orca HOMELAB-D9). The
	// Nix assertions refuse a repository-scope entry without it; Validate
	// refuses one again.
	AllowRepositoryScope bool
	Entries              []Entry
}

// The file's own shape, key for key.
type fileConfig struct {
	Slots                int                    `json:"slots"`
	AllowRepositoryScope bool                   `json:"allowRepositoryScope"`
	Profiles             map[string]fileProfile `json:"profiles"`
	Repositories         map[string]fileEntry   `json:"repositories"`
}

type fileProfile struct {
	Image string `json:"image"`
}

type fileEntry struct {
	Owner                   string          `json:"owner"`
	Repo                    string          `json:"repo"`
	Scope                   Scope           `json:"scope"`
	Group                   *string         `json:"group"`
	Label                   string          `json:"label"`
	Profile                 string          `json:"profile"`
	Priority                int             `json:"priority"`
	MaxSlots                int             `json:"maxSlots"`
	Public                  bool            `json:"public"`
	AllowPublicRepositories bool            `json:"allowPublicRepositories"`
	Caches                  []string        `json:"caches"`
	Services                json.RawMessage `json:"services"`
	// An entry's own job limit, which only ./runner reads, for a run
	// that names the entry. Optional: the file carries it only when the
	// entry sets it.
	MaxJobSeconds int `json:"maxJobSeconds"`
	// Whether ./runner boots the image's simulator before the entry's
	// runner registers, which only ./runner reads. Optional, as
	// maxJobSeconds is.
	BootSimulator bool `json:"bootSimulator"`
}

// LoadConfig reads and validates the repositories file.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	c, err := ParseConfig(f)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ParseConfig reads the file's JSON, refusing unknown keys, then validates
// it. Entries come out sorted by name, so nothing depends on map order.
func ParseConfig(r io.Reader) (Config, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var fc fileConfig
	if err := dec.Decode(&fc); err != nil {
		return Config{}, err
	}
	c := Config{Slots: fc.Slots, AllowRepositoryScope: fc.AllowRepositoryScope, Profiles: map[string]bool{}, Images: map[string]string{}}
	for name, p := range fc.Profiles {
		c.Profiles[name] = true
		c.Images[name] = p.Image
	}
	for _, name := range slices.Sorted(maps.Keys(fc.Repositories)) {
		fe := fc.Repositories[name]
		e := Entry{
			Name: name, Owner: fe.Owner, Repo: fe.Repo, Scope: fe.Scope,
			Label: fe.Label, Profile: fe.Profile, Priority: fe.Priority, MaxSlots: fe.MaxSlots,
			Public: fe.Public, AllowPublicRepositories: fe.AllowPublicRepositories,
			Docker: len(fe.Services) > 0 && string(fe.Services) != "null",
		}
		if fe.Group != nil {
			e.Group = *fe.Group
		}
		c.Entries = append(c.Entries, e)
	}
	return c, c.Validate()
}

// deployedRepos are deployed as root by the Studio and the NAS, so no App
// with Administration is ever installed on them and no entry may name them
// (section 1). Matched by repository name whatever the owner, which refuses
// more than the record names, never less.
var deployedRepos = []string{"homelab", "kylejs-macOS-bootstrap"}

// Validate refuses a config the record forbids.
func (c Config) Validate() error {
	var errs []error
	if c.Slots < 1 || c.Slots > SlotCap {
		errs = append(errs, fmt.Errorf("slots is %d: it must be 1 to %d", c.Slots, SlotCap))
	}
	names := map[string]bool{}
	labels := map[string]string{}
	for _, e := range c.Entries {
		where := fmt.Sprintf("entry %q", e.Name)
		if e.Name == "" || e.Owner == "" || e.Repo == "" || e.Label == "" {
			errs = append(errs, fmt.Errorf("%s: name, owner, repo and label are all required", where))
		}
		if names[e.Name] {
			errs = append(errs, fmt.Errorf("%s: two entries have this name", where))
		}
		names[e.Name] = true
		if other, ok := labels[strings.ToLower(e.Label)]; ok {
			errs = append(errs, fmt.Errorf("%s: label %q is also entry %q's; labels are unique (section 4)", where, e.Label, other))
		}
		labels[strings.ToLower(e.Label)] = e.Name
		switch e.Scope {
		case ScopeOrganization:
			if e.Group == "" {
				errs = append(errs, fmt.Errorf("%s: organization scope needs a group", where))
			}
		case ScopeRepository:
			if e.Group != "" {
				errs = append(errs, fmt.Errorf("%s: repository scope takes no group", where))
			}
			if !c.AllowRepositoryScope {
				errs = append(errs, fmt.Errorf("%s: repository scope needs allowRepositoryScope (D1)", where))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: scope %q is neither organization nor repository", where, e.Scope))
		}
		for _, d := range deployedRepos {
			if strings.EqualFold(e.Repo, d) {
				errs = append(errs, fmt.Errorf("%s: %s is deployed as root and is never served (section 1)", where, e.Repo))
			}
		}
		if e.Public != e.AllowPublicRepositories {
			errs = append(errs, fmt.Errorf("%s: public and allowPublicRepositories must agree (section 8)", where))
		}
		if c.Profiles != nil && !c.Profiles[e.Profile] {
			errs = append(errs, fmt.Errorf("%s: profile %q is not in profiles (section 9)", where, e.Profile))
		}
		if e.MaxSlots < 0 || e.MaxSlots > SlotCap {
			errs = append(errs, fmt.Errorf("%s: maxSlots is %d: it must be 0 (the default) to %d", where, e.MaxSlots, SlotCap))
		}
	}
	return errors.Join(errs...)
}

// maxSlots is the entry's cap while another entry has demand.
func (c Config) maxSlots(e Entry) int {
	if e.MaxSlots > 0 {
		return min(e.MaxSlots, c.Slots)
	}
	return max(c.Slots-1, 1)
}
