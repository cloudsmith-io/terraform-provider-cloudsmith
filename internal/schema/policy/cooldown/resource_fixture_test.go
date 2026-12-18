// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	cloudsmithv2 "github.com/cloudsmith-io/cloudsmith-go-v2"
	v2retry "github.com/cloudsmith-io/cloudsmith-go-v2/retry"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/provider"
	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/util"
)

const (
	fixtureWorkspace = "fixture-workspace"
	fixtureSlug      = "cooldown-slug"
	defaultName      = "Cooldown period"
	defaultDesc      = "Holds newly published packages."
	resourceAddr     = "cloudsmith_cooldown_policy.test"
)

// cooldownAPI is an in-memory stand-in for the cooldown guide endpoints. It
// mirrors the server's rules that shape the provider: POST fills defaults,
// PUT keeps omitted fields, GET sorts lists and returns every field.
type cooldownAPI struct {
	t *testing.T

	mu       sync.Mutex
	exists   bool
	body     map[string]interface{}
	puts     []map[string]interface{}
	creates  int
	deletes  int
	getError *fixtureError
	// warnings are settings warnings, which only POST and PUT return.
	warnings []map[string]string
	// hideActionRemoved is true once someone deletes the policy's HIDDEN
	// action. A PUT adds it back.
	hideActionRemoved bool
	// actionWarnings flag set-state actions other than HIDDEN. GET and PUT
	// return them.
	actionWarnings []map[string]string
	// staleNextRead makes GETs after the next write return the policy as it
	// was before the write, as a lagging read replica would, until catchUp is
	// called. For a create, those GETs are 404s.
	staleNextRead bool
	stale         *staleSnapshot
	// postAttempts counts every POST, including ones the server refused.
	postAttempts int
	// loseNextPostResponse commits the next POST but answers 502, as a proxy
	// that dropped the real response would.
	loseNextPostResponse bool
}

type staleSnapshot struct {
	exists bool
	body   map[string]interface{}
}

// snapshotForStaleRead records the policy as it is before a write, if a
// stale read was asked for.
func (a *cooldownAPI) snapshotForStaleRead() {
	if !a.staleNextRead {
		return
	}
	a.staleNextRead = false
	a.stale = &staleSnapshot{exists: a.exists}
	if a.exists {
		a.stale.body = sortedBody(a.body)
	}
}

// catchUp ends a stale read: the replica has the latest write.
func (a *cooldownAPI) catchUp(*terraform.State) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stale = nil
	return nil
}

type fixtureError struct {
	status int
	code   string
	detail string
}

func newCooldownAPI(t *testing.T) (*cooldownAPI, *schema.Provider) {
	t.Helper()
	return newCooldownAPIWithRetries(t, false)
}

// newCooldownAPIWithRetries keeps the SDK's default retry policy when
// sdkRetries is true, as the real provider does.
func newCooldownAPIWithRetries(t *testing.T, sdkRetries bool) (*cooldownAPI, *schema.Provider) {
	t.Helper()
	api := &cooldownAPI{t: t}
	server := httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(server.Close)

	opts := []cloudsmithv2.SDKOption{cloudsmithv2.WithServerURL(server.URL)}
	if !sdkRetries {
		opts = append(opts, cloudsmithv2.WithRetryConfig(v2retry.Config{Strategy: "none"}))
	}
	pc := &util.ProviderConfig{V2ApiClient: cloudsmithv2.New(opts...)}
	p := provider.Provider()
	p.ConfigureContextFunc = func(context.Context, *schema.ResourceData) (interface{}, diag.Diagnostics) {
		return pc, nil
	}
	return api, p
}

func (a *cooldownAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	base := "/v2/workspaces/" + fixtureWorkspace + "/policies"
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case r.Method == http.MethodPost && path == base+"/guides/cooldown":
		a.postAttempts++
		var req map[string]interface{}
		if !a.decode(w, r, &req) {
			return
		}
		if a.exists {
			a.writeError(w, fixtureError{http.StatusConflict, "", "A workspace can have only one index-applicable policy."})
			return
		}
		a.snapshotForStaleRead()
		a.body = map[string]interface{}{
			"name":        defaultName,
			"description": defaultDesc,
			"enabled":     true,
		}
		a.storeWritable(req)
		vars := defaultVariables()
		for k, v := range req["variables"].(map[string]interface{}) {
			vars[k] = v
		}
		a.body["variables"] = vars
		a.exists = true
		a.creates++
		if a.loseNextPostResponse {
			a.loseNextPostResponse = false
			http.Error(w, "upstream timed out", http.StatusBadGateway)
			return
		}
		a.writePolicy(w, http.StatusCreated, a.warnings)
	case path == base+"/"+fixtureSlug+"/guides/cooldown" && r.Method == http.MethodGet:
		if a.getError != nil {
			a.writeError(w, *a.getError)
			return
		}
		exists, current := a.exists, a.body
		if a.stale != nil {
			exists, current = a.stale.exists, a.stale.body
		}
		if !exists {
			a.writeError(w, fixtureError{http.StatusNotFound, "not_found", "Not found."})
			return
		}
		body := sortedBody(current)
		body["has_hide_action"] = !a.hideActionRemoved
		body["warnings"] = append([]map[string]string{}, a.actionWarnings...)
		_ = json.NewEncoder(w).Encode(body)
	case path == base+"/"+fixtureSlug+"/guides/cooldown" && r.Method == http.MethodPut:
		if !a.exists {
			a.writeError(w, fixtureError{http.StatusNotFound, "not_found", "Not found."})
			return
		}
		var req map[string]interface{}
		if !a.decode(w, r, &req) {
			return
		}
		a.snapshotForStaleRead()
		a.puts = append(a.puts, req)
		a.storeWritable(req)
		if vars, ok := req["variables"].(map[string]interface{}); ok {
			stored := a.body["variables"].(map[string]interface{})
			for k, v := range vars {
				stored[k] = v
			}
		}
		a.hideActionRemoved = false
		a.writePolicy(w, http.StatusOK, append(append([]map[string]string{}, a.warnings...), a.actionWarnings...))
	case path == base+"/"+fixtureSlug && r.Method == http.MethodGet:
		// The non-guide policy lookup the provider falls back to when the guide
		// is unavailable. It answers even while getError fails the guide GET.
		if !a.exists {
			a.writeError(w, fixtureError{http.StatusNotFound, "not_found", "Not found."})
			return
		}
		a.writePolicy(w, http.StatusOK, nil)
	case path == base+"/"+fixtureSlug && r.Method == http.MethodDelete:
		a.exists = false
		a.deletes++
		w.WriteHeader(http.StatusNoContent)
	default:
		a.t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}
}

func (a *cooldownAPI) decode(w http.ResponseWriter, r *http.Request, into *map[string]interface{}) bool {
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(into); err != nil {
		a.t.Errorf("decode %s body: %v", r.Method, err)
		http.Error(w, "invalid body", http.StatusBadRequest)
		return false
	}
	return true
}

// storeWritable copies the writable fields from a request into the policy. It
// trims outer whitespace from name and description, as the real API does.
func (a *cooldownAPI) storeWritable(req map[string]interface{}) {
	for _, k := range []string{"name", "description", "enabled"} {
		if v, ok := req[k]; ok {
			if s, isStr := v.(string); isStr && k != "enabled" {
				v = strings.TrimSpace(s)
			}
			a.body[k] = v
		}
	}
}

func (a *cooldownAPI) writePolicy(w http.ResponseWriter, status int, warnings []map[string]string) {
	if warnings == nil {
		warnings = []map[string]string{}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"slug_perm":   fixtureSlug,
		"name":        a.body["name"],
		"description": a.body["description"],
		"enabled":     a.body["enabled"],
		"rego":        "package cloudsmith",
		"version":     1,
		"read_only":   true,
		"created_at":  "2026-12-16T00:00:00Z",
		"updated_at":  "2026-12-16T00:00:00Z",
		"guide":       "cooldown",
		"actions":     a.actions(),
		"warnings":    warnings,
	})
}

// actions returns the policy's actions as a write response lists them: the
// HIDDEN action, which every write adds if it's missing.
func (a *cooldownAPI) actions() []interface{} {
	if a.hideActionRemoved {
		return []interface{}{}
	}
	return []interface{}{map[string]interface{}{
		"action_type":   "SetPackageState",
		"slug_perm":     "hide-action",
		"precedence":    1,
		"created_at":    "2026-12-16T00:00:00Z",
		"updated_at":    "2026-12-16T00:00:00Z",
		"effect":        "SetPackageState",
		"package_state": "HIDDEN",
	}}
}

func (a *cooldownAPI) writeError(w http.ResponseWriter, e fixtureError) {
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": e.detail, "code": e.code})
}

func (a *cooldownAPI) setVariable(key string, value interface{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.body["variables"].(map[string]interface{})[key] = value
}

func (a *cooldownAPI) variable(key string) interface{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.body["variables"].(map[string]interface{})[key]
}

// removeHideAction deletes the HIDDEN action and adds a QUARANTINED one, as
// someone editing the policy's actions in the UI might.
func (a *cooldownAPI) removeHideAction() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hideActionRemoved = true
	a.actionWarnings = []map[string]string{{
		"field":   "actions",
		"value":   "quarantine-action",
		"code":    "setStateActionNotHidden",
		"message": "Cached packages can be set to QUARANTINED instead of hidden, and the cooldown won't change them back.",
	}}
}

func (a *cooldownAPI) hasHideAction() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.hideActionRemoved
}

func (a *cooldownAPI) lastPut() map[string]interface{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.puts) == 0 {
		return nil
	}
	return a.puts[len(a.puts)-1]
}

func defaultVariables() map[string]interface{} {
	return map[string]interface{}{
		"included_repositories":   []interface{}{},
		"excluded_repositories":   []interface{}{},
		"include_cached_packages": false,
		"exempt_package_prefixes": map[string]interface{}{},
		"exempt_package_names":    map[string]interface{}{},
		"exempt_package_versions": map[string]interface{}{},
	}
}

// sortedBody returns the body as GET does: every list sorted. Map keys are
// sorted by encoding/json already.
func sortedBody(body map[string]interface{}) map[string]interface{} {
	raw, _ := json.Marshal(body)
	var out map[string]interface{}
	_ = json.Unmarshal(raw, &out)
	sortLists(out)
	return out
}

func sortLists(v interface{}) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, child := range t {
			if list, ok := child.([]interface{}); ok {
				sort.Slice(list, func(i, j int) bool { return fmt.Sprint(list[i]) < fmt.Sprint(list[j]) })
				t[k] = list
			}
			sortLists(child)
		}
	case []interface{}:
		for _, child := range t {
			sortLists(child)
		}
	}
}

func fullConfig() string {
	return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace               = %q
  name                    = "Fixture cooldown"
  description             = "Fixture description"
  cooldown_days           = 14
  included_formats        = ["python", "npm"]
  included_repositories   = ["repo-b", "repo-a"]
  excluded_repositories   = ["internal-tools"]
  include_cached_packages = true

  exempt_package_prefixes {
    format   = "npm"
    prefixes = ["@acme/"]
  }

  exempt_package_names {
    format = "maven"
    names  = ["com.acme:commons-lang3"]
  }

  exempt_package_versions {
    format   = "npm"
    package  = "lodash"
    versions = ["4.17.21", "4.17.20"]
  }

  exempt_package_versions {
    format   = "npm"
    package  = "left-pad"
    versions = ["1.3.0"]
  }
}
`, fixtureWorkspace)
}

func minimalConfig(days int) string {
	return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = %d
  included_formats = ["npm"]
}
`, fixtureWorkspace, days)
}

func TestCooldownPolicyFixtureLifecycle(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		CheckDestroy: func(*terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			if api.exists || api.deletes != 1 {
				return fmt.Errorf("policy not destroyed: exists=%t deletes=%d", api.exists, api.deletes)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				// Create with every field. The framework then plans again and
				// fails on any diff, which covers set ordering and the
				// flattening of the exemption maps.
				Config: fullConfig(),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceAddr, "id", fixtureSlug),
					resource.TestCheckResourceAttr(resourceAddr, "slug_perm", fixtureSlug),
					resource.TestCheckResourceAttr(resourceAddr, "name", "Fixture cooldown"),
					resource.TestCheckResourceAttr(resourceAddr, "cooldown_days", "14"),
					resource.TestCheckResourceAttr(resourceAddr, "included_formats.#", "2"),
					resource.TestCheckResourceAttr(resourceAddr, "include_cached_packages", "true"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_versions.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs(resourceAddr, "exempt_package_versions.*", map[string]string{
						"format": "npm", "package": "lodash", "versions.#": "2",
					}),
				),
			},
			{
				// Drop every optional block and list. The PUT must carry
				// explicit empty values, or the server keeps the old ones.
				Config: minimalConfig(14),
				Check: resource.ComposeTestCheckFunc(
					func(*terraform.State) error { return assertFullPut(api.lastPut()) },
					resource.TestCheckResourceAttr(resourceAddr, "included_repositories.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_versions.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "include_cached_packages", "false"),
					// Optional+Computed: removing them from config keeps the
					// last values instead of planning a change.
					resource.TestCheckResourceAttr(resourceAddr, "name", "Fixture cooldown"),
				),
			},
			{
				ResourceName:      resourceAddr,
				ImportState:       true,
				ImportStateId:     fixtureWorkspace + "." + fixtureSlug,
				ImportStateVerify: true,
			},
		},
	})
}

func TestCooldownPolicyFixtureClearDescription(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	withDescription := func(desc string) string {
		return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  description      = %q
  cooldown_days    = 7
  included_formats = ["npm"]
}
`, fixtureWorkspace, desc)
	}

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: withDescription("Set by Terraform")},
			{
				Config: withDescription(""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceAddr, "description", ""),
					func(*terraform.State) error {
						put := api.lastPut()
						if put == nil {
							return fmt.Errorf("no PUT was sent")
						}
						if v, ok := put["description"]; !ok || v != nil {
							return fmt.Errorf("PUT description = %v (present %t), want null", v, ok)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestCooldownPolicyFixtureIgnoredDescription(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	config := func(days int) string {
		return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = %d
  included_formats = ["npm"]
  description      = ""
  lifecycle {
    ignore_changes = [description]
  }
}
`, fixtureWorkspace, days)
	}

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: config(7)},
			{
				// A description set outside Terraform must survive a change to
				// another attribute, because ignore_changes covers it.
				PreConfig: func() {
					api.mu.Lock()
					api.body["description"] = "Keep this note"
					api.mu.Unlock()
				},
				Config: config(14),
				Check:  resource.TestCheckResourceAttr(resourceAddr, "description", "Keep this note"),
			},
		},
	})
}

func TestCooldownPolicyFixtureServerDefaults(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			Config: minimalConfig(7),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(resourceAddr, "name", defaultName),
				resource.TestCheckResourceAttr(resourceAddr, "description", defaultDesc),
				resource.TestCheckResourceAttr(resourceAddr, "enabled", "true"),
			),
		}},
	})
}

func TestCooldownPolicyFixtureDriftIsReverted(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				// Someone edits the policy in the UI.
				PreConfig: func() {
					api.setVariable("cooldown_days", 30)
					api.setVariable("excluded_repositories", []interface{}{"added-in-ui"})
				},
				Config:             minimalConfig(7),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: minimalConfig(7),
				Check: func(*terraform.State) error {
					if got := fmt.Sprint(api.variable("cooldown_days")); got != "7" {
						return fmt.Errorf("cooldown_days on server = %s, want 7", got)
					}
					if got := fmt.Sprint(api.variable("excluded_repositories")); got != "[]" {
						return fmt.Errorf("excluded_repositories on server = %s, want []", got)
					}
					return nil
				},
			},
		},
	})
}

func TestCooldownPolicyFixtureDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				// A 404 on read drops the resource from state, so the plan
				// creates it again.
				PreConfig: func() {
					api.mu.Lock()
					api.exists = false
					api.mu.Unlock()
				},
				Config: minimalConfig(7),
				Check: func(*terraform.State) error {
					api.mu.Lock()
					defer api.mu.Unlock()
					if api.creates != 2 {
						return fmt.Errorf("creates = %d, want 2", api.creates)
					}
					return nil
				},
			},
		},
	})
}

func TestCooldownPolicyFixtureUnavailableGuide(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				// The guide 404s but the policy still exists: planning must stop
				// rather than drop a live policy from state and recreate it.
				PreConfig: func() {
					api.mu.Lock()
					api.getError = &fixtureError{
						status: http.StatusNotFound,
						detail: "This feature is not available for this workspace.",
					}
					api.mu.Unlock()
				},
				Config:      minimalConfig(7),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`still exists`),
			},
			{
				// Restore guide access so the framework's destroy can read.
				PreConfig: func() {
					api.mu.Lock()
					api.getError = nil
					api.mu.Unlock()
				},
				Config: minimalConfig(7),
			},
		},
	})
}

func TestCooldownPolicyFixtureReadConflictIsAnError(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				PreConfig: func() {
					api.mu.Lock()
					api.getError = &fixtureError{
						status: http.StatusConflict,
						detail: "The policy was edited in a way the cooldown guide can't represent.",
					}
					api.mu.Unlock()
				},
				Config:      minimalConfig(7),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`edited in a way the cooldown guide can't represent`),
			},
			{
				// Clear the conflict so the framework's destroy can read.
				PreConfig: func() {
					api.mu.Lock()
					api.getError = nil
					api.mu.Unlock()
				},
				Config: minimalConfig(7),
			},
		},
	})
}

func TestCooldownPolicyFixtureCreateIsNotRetried(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPIWithRetries(t, true)
	api.loseNextPostResponse = true

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			// A retry would hit the policy the first POST committed and fail
			// with a misleading 409, so the 502 must surface as is.
			Config:      minimalConfig(7),
			ExpectError: regexp.MustCompile(`upstream timed out`),
		}},
	})
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.postAttempts != 1 {
		t.Errorf("POST attempts = %d, want 1: the SDK retried a create", api.postAttempts)
	}
}

func TestCooldownPolicyFixtureCreateConflictSuggestsImport(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	api.exists = true
	api.body = map[string]interface{}{
		"name": defaultName, "description": defaultDesc, "enabled": true, "variables": defaultVariables(),
	}

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			Config:      minimalConfig(7),
			ExpectError: regexp.MustCompile(`terraform import cloudsmith_cooldown_policy`),
		}},
	})
}

func TestCooldownPolicyFixtureRejectsDuplicateExemptions(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = 7
  included_formats = ["npm"]

  exempt_package_names {
    format = "npm"
    names  = ["a"]
  }

  exempt_package_names {
    format = "npm"
    names  = ["b"]
  }
}
`, fixtureWorkspace),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`exempt_package_names: format "npm" appears in more than one block`),
		}},
	})
}

func TestCooldownPolicyFixtureRejectsRedundantVersionExemption(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			// Exempting every version and then one version of the same package
			// is contradictory; the API rejects it, so the plan must too.
			Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = 7
  included_formats = ["npm"]

  exempt_package_names {
    format = "npm"
    names  = ["lodash"]
  }

  exempt_package_versions {
    format   = "npm"
    package  = "lodash"
    versions = ["4.17.21"]
  }
}
`, fixtureWorkspace),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`all versions of npm package "lodash" are already exempt`),
		}},
	})
}

func TestCooldownPolicyFixtureRejectsRepositoryPath(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			// A repository path must fail validation, not reach apply. A package
			// prefix with a slash stays valid, so the rule is repository-only.
			Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace             = %q
  cooldown_days         = 7
  included_formats      = ["npm"]
  included_repositories = ["acme/tools"]
}
`, fixtureWorkspace),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`repository slug`),
		}},
	})
}

func TestCooldownPolicyFixtureTrimsPaddedFields(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		// The API trims outer whitespace from name and description. Without a
		// diff suppressor the post-apply plan would be non-empty, re-adding the
		// padding on every refresh; this step's idempotency check guards that.
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = 7
  included_formats = ["npm"]
  name             = "Release hold "
  description      = "  Hold npm releases  "
}
`, fixtureWorkspace),
		}},
	})
}

// TestCooldownPolicyFixtureRejectsUnknownFormat checks that an unsupported
// package format is rejected at plan time, before any request reaches the
// server, for both included_formats and an exemption's format. The values used
// (pypi, golang) are aliases the API also rejects, so the provider stays in
// step with the server's CooldownFormatField choices.
func TestCooldownPolicyFixtureRejectsUnknownFormat(t *testing.T) {
	t.Parallel()
	_, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = 7
  included_formats = ["pypi"]
}
`, fixtureWorkspace),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`to be one of`),
			},
			{
				Config: fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  cooldown_days    = 7
  included_formats = ["npm"]

  exempt_package_prefixes {
    format   = "golang"
    prefixes = ["example.com/"]
  }
}
`, fixtureWorkspace),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`to be one of`),
			},
		},
	})
}

// assertFullPut checks that a PUT sent every variable, including the empty
// ones, since the server keeps whatever a PUT leaves out.
func assertFullPut(put map[string]interface{}) error {
	if put == nil {
		return fmt.Errorf("no PUT was sent")
	}
	vars, ok := put["variables"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("PUT has no variables: %v", put)
	}
	want := map[string]string{
		"cooldown_days":           "14",
		"included_formats":        "[npm]",
		"included_repositories":   "[]",
		"excluded_repositories":   "[]",
		"include_cached_packages": "false",
		"exempt_package_prefixes": "map[]",
		"exempt_package_names":    "map[]",
		"exempt_package_versions": "map[]",
	}
	for key, value := range want {
		got, present := vars[key]
		if !present {
			return fmt.Errorf("PUT omitted variables.%s", key)
		}
		if fmt.Sprint(got) != value {
			return fmt.Errorf("PUT variables.%s = %v, want %s", key, got, value)
		}
	}
	return nil
}

func TestCooldownPolicyFixtureHideActionIsRestored(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{
				Config: minimalConfig(7),
				Check:  resource.TestCheckResourceAttr(resourceAddr, "has_hide_action", "true"),
			},
			{
				// Someone deletes the HIDDEN action in the UI.
				PreConfig:          api.removeHideAction,
				Config:             minimalConfig(7),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// The update puts the action back, and the plan after it is empty.
				Config: minimalConfig(7),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceAddr, "has_hide_action", "true"),
					func(*terraform.State) error {
						if !api.hasHideAction() {
							return fmt.Errorf("HIDDEN action not restored on server")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestCooldownPolicyFixtureReadReturnsActionWarnings(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	ctx := context.Background()
	meta, diags := p.ConfigureContextFunc(ctx, nil)
	if diags.HasError() {
		t.Fatalf("configure: %v", diags)
	}

	api.mu.Lock()
	api.exists = true
	api.body = map[string]interface{}{
		"name": defaultName, "description": defaultDesc, "enabled": true, "variables": defaultVariables(),
	}
	api.body["variables"].(map[string]interface{})["cooldown_days"] = 7
	api.body["variables"].(map[string]interface{})["included_formats"] = []interface{}{"npm"}
	api.mu.Unlock()
	api.removeHideAction()

	r := p.ResourcesMap["cloudsmith_cooldown_policy"]
	d := r.TestResourceData()
	d.SetId(fixtureSlug)
	_ = d.Set("workspace", fixtureWorkspace)

	diags = r.ReadContext(ctx, d, meta)
	if len(diags) != 1 || diags[0].Severity != diag.Warning {
		t.Fatalf("diags = %#v, want one warning", diags)
	}
	if !strings.Contains(diags[0].Summary, "QUARANTINED") {
		t.Errorf("summary = %q, want the QUARANTINED warning", diags[0].Summary)
	}
	if got := d.Get("has_hide_action").(bool); got {
		t.Errorf("has_hide_action = true, want false")
	}
}

// An empty exemption list exempts nothing, the same as no key, and the API
// accepts one from clients other than Terraform. It must not show as a diff.
func TestCooldownPolicyFixtureEmptyExemptionListsAreIgnored(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				// Another API client saves empty lists.
				PreConfig: func() {
					api.setVariable("exempt_package_prefixes", map[string]interface{}{"npm": []interface{}{}})
					api.setVariable("exempt_package_names", map[string]interface{}{"maven": []interface{}{}})
					api.setVariable("exempt_package_versions", map[string]interface{}{
						"npm": map[string]interface{}{"lodash": []interface{}{}},
					})
				},
				Config:   minimalConfig(7),
				PlanOnly: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_prefixes.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_names.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_versions.#", "0"),
				),
			},
		},
	})
}

// Create and Update show the write response's warnings, plus the read's, with
// each warning once: the action warning comes back from both.
func TestCooldownPolicyFixtureUpdateShowsEachWarningOnce(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	ctx := context.Background()
	meta, diags := p.ConfigureContextFunc(ctx, nil)
	if diags.HasError() {
		t.Fatalf("configure: %v", diags)
	}

	api.mu.Lock()
	api.exists = true
	api.body = map[string]interface{}{
		"name": defaultName, "description": defaultDesc, "enabled": true, "variables": defaultVariables(),
	}
	api.warnings = []map[string]string{{
		"field": "exempt_package_prefixes", "format": "npm", "value": "@",
		"code": "shortPrefix", "message": "Prefix is very short.",
	}}
	api.mu.Unlock()
	api.removeHideAction()

	r := p.ResourcesMap["cloudsmith_cooldown_policy"]
	d := schema.TestResourceDataRaw(t, r.Schema, map[string]interface{}{
		"workspace":        fixtureWorkspace,
		"cooldown_days":    7,
		"included_formats": []interface{}{"npm"},
		"exempt_package_prefixes": []interface{}{
			map[string]interface{}{"format": "npm", "prefixes": []interface{}{"@"}},
		},
	})
	d.SetId(fixtureSlug)

	diags = r.UpdateContext(ctx, d, meta)
	if diags.HasError() {
		t.Fatalf("update: %v", diags)
	}
	var summaries []string
	for _, w := range diags {
		if w.Severity != diag.Warning {
			t.Errorf("diag %q has severity %v, want a warning", w.Summary, w.Severity)
		}
		summaries = append(summaries, w.Summary)
	}
	sort.Strings(summaries)
	want := []string{
		"Cached packages can be set to QUARANTINED instead of hidden, and the cooldown won't change them back.",
		"Prefix is very short.",
	}
	if fmt.Sprint(summaries) != fmt.Sprint(want) {
		t.Errorf("warnings = %q, want %q", summaries, want)
	}
}

// The API serves GETs from a read replica, so a read straight after a write
// can return the old policy. Create and update must not depend on one.
func TestCooldownPolicyFixtureStaleReadAfterUpdate(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{
			{Config: minimalConfig(7)},
			{
				PreConfig: func() {
					api.mu.Lock()
					defer api.mu.Unlock()
					api.staleNextRead = true
				},
				Config: minimalConfig(8),
				Check: resource.ComposeTestCheckFunc(
					api.catchUp,
					resource.TestCheckResourceAttr(resourceAddr, "cooldown_days", "8"),
				),
			},
		},
	})
}

func TestCooldownPolicyFixtureStaleReadAfterCreate(t *testing.T) {
	t.Parallel()
	api, p := newCooldownAPI(t)
	api.staleNextRead = true

	resource.UnitTest(t, resource.TestCase{
		Providers: map[string]*schema.Provider{"cloudsmith": p},
		Steps: []resource.TestStep{{
			Config: minimalConfig(7),
			Check: resource.ComposeTestCheckFunc(
				api.catchUp,
				resource.TestCheckResourceAttr(resourceAddr, "slug_perm", fixtureSlug),
				resource.TestCheckResourceAttr(resourceAddr, "name", defaultName),
				resource.TestCheckResourceAttr(resourceAddr, "description", defaultDesc),
				resource.TestCheckResourceAttr(resourceAddr, "has_hide_action", "true"),
			),
		}},
	})
}
