package scheduler

import (
	"errors"
	"fmt"
	"strings"
)

// The repository entries the scheduler serves: DESIGN.md section 8's
// `ci.repositories`, as HOMELAB-4 will hand them over from the Nix config.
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

// Entry is one repository the slots may serve.
type Entry struct {
	Name     string `json:"name"`
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	App      string `json:"app"`
	Scope    Scope  `json:"scope"`
	Group    string `json:"group,omitempty"`
	Label    string `json:"label"`
	Profile  string `json:"profile"`
	Priority int    `json:"priority"`
	// MaxSlots caps the entry while another entry has demand (section 7).
	// 0 means the record's default, slots - 1.
	MaxSlots int  `json:"maxSlots,omitempty"`
	Public   bool `json:"public"`
	// AllowPublicRepositories is the per-entry flag only Kyle sets (section
	// 6, decision D2). Without it a run that reports itself public is
	// untrusted, whatever Public says.
	AllowPublicRepositories bool `json:"allowPublicRepositories"`
	// Disabled keeps an entry in the config but unpolled. Section 8 has no
	// such field: the task's criteria ask for "configured, enabled"
	// repositories, and an entry is enabled unless this is set.
	Disabled bool `json:"disabled,omitempty"`
	Docker   bool `json:"docker,omitempty"`
}

func (e Entry) repo() Repo { return Repo{Owner: e.Owner, Name: e.Repo} }

func (e Entry) installation() Installation { return Installation{App: e.App, Owner: e.Owner} }

func (e Entry) target() Target {
	if e.Scope == ScopeOrganization {
		return Target{Owner: e.Owner, Group: e.Group}
	}
	return Target{Owner: e.Owner, Repo: e.Repo}
}

// Config is the whole of section 8's `ci` set that the scheduler reads.
type Config struct {
	Slots int `json:"slots"`
	// AllowRepositoryScope may be true only once registration at repository
	// scope goes through the key holder (section 1, D1 B, HOMELAB-18).
	AllowRepositoryScope bool    `json:"allowRepositoryScope"`
	Entries              []Entry `json:"repositories"`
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
		if e.Name == "" || e.Owner == "" || e.Repo == "" || e.App == "" || e.Label == "" {
			errs = append(errs, fmt.Errorf("%s: name, owner, repo, app and label are all required", where))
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
