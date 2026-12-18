// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

// Package cooldown implements cloudsmith_cooldown_policy, which manages a
// cooldown policy through the API's cooldown guide endpoints instead of raw
// Rego.
package cooldown

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/cloudsmith-io/cloudsmith-go-v2/models/apierrors"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/customdiff"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"

	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/util"
)

// Server-side minimum for cooldown_days (MIN_COOLDOWN_DAYS in the API).
const minCooldownDays = 1

// cooldownFormats are the package formats the cooldown guide accepts. They
// match the API's CooldownFormatEnum; the server rejects any other value. Keep
// sorted.
var cooldownFormats = []string{
	"cargo", "conda", "docker", "go", "maven", "npm", "nuget", "python", "ruby",
}

// cooldownFormatList renders cooldownFormats for descriptions, e.g.
// "`cargo`, `conda`, ...".
var cooldownFormatList = "`" + strings.Join(cooldownFormats, "`, `") + "`"

func importCooldownPolicy(_ context.Context, d *schema.ResourceData, _ interface{}) ([]*schema.ResourceData, error) {
	parts := strings.SplitN(d.Id(), ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf(
			"invalid import ID, must be of the form <workspace>.<policy_slug_perm>, got: %s", d.Id(),
		)
	}
	_ = d.Set("workspace", parts[0])
	d.SetId(parts[1])
	return []*schema.ResourceData{d}, nil
}

func resourceCooldownPolicyCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	pc := m.(*util.ProviderConfig)
	workspace := util.RequiredString(d, "workspace")

	body := guideWrite{Enabled: d.Get("enabled").(bool), Variables: expandVariables(d)}
	// Only send name and description when they are in config, so the server
	// fills in its defaults otherwise.
	if name, ok := configString(d, "name"); ok {
		body.Name = &name
	}
	if description, ok := configString(d, "description"); ok {
		setDescription(&body, description)
	}

	saved, err := createGuide(ctx, pc, workspace, body)
	if err != nil {
		summary := fmt.Sprintf("creating cooldown policy in workspace %q: %s", workspace, formatError(err))
		if statusCode(err) == http.StatusConflict {
			// A workspace holds one index-applicable policy, so the usual
			// cause is a cooldown policy made outside Terraform.
			return diag.Diagnostics{{
				Severity: diag.Error,
				Summary:  summary,
				Detail: "If the workspace already has a cooldown policy, import it instead of creating one: " +
					fmt.Sprintf("terraform import cloudsmith_cooldown_policy.<name> %s.<policy_slug_perm>", workspace),
			}}
		}
		return diag.Diagnostics{{Severity: diag.Error, Summary: summary}}
	}
	if saved.SlugPerm == "" {
		return diag.Errorf("creating cooldown policy in workspace %q: the server returned no slug_perm for the policy", workspace)
	}
	d.SetId(saved.SlugPerm)
	setSavedState(d, saved, body.Enabled)
	return warningDiags(saved.Warnings)
}

func resourceCooldownPolicyRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	pc := m.(*util.ProviderConfig)
	workspace := util.RequiredString(d, "workspace")

	guide, err := readGuide(ctx, pc, workspace, d.Id())
	if err != nil {
		if statusCode(err) == http.StatusNotFound {
			// The guide also 404s when the workspace lacks policy-as-code
			// access, even though the policy still exists. Confirm it is really
			// gone before dropping it from state, so a plan downgrade or a
			// transient 404 can't silently orphan a live policy.
			if _, lookupErr := pc.V2ApiClient.Workspaces.WorkspacesPoliciesRetrieve(ctx, d.Id(), workspace); lookupErr != nil {
				if statusCode(lookupErr) == http.StatusNotFound {
					d.SetId("")
					return nil
				}
				return diag.Errorf("checking cooldown policy %q in workspace %q: %s", d.Id(), workspace, formatError(lookupErr))
			}
			return diag.Errorf("cooldown policy %q still exists in workspace %q but its cooldown settings are unavailable; confirm the workspace has policy-as-code access, then retry", d.Id(), workspace)
		}
		return readErrorDiags(workspace, d.Id(), err)
	}

	_ = d.Set("slug_perm", d.Id())
	_ = d.Set("name", guide.Name)
	description := ""
	if guide.Description != nil {
		description = *guide.Description
	}
	_ = d.Set("description", description)
	_ = d.Set("enabled", guide.Enabled)
	_ = d.Set("has_hide_action", guide.HasHideAction)
	flattenVariables(d, guide.Variables)
	// Shown on every plan and refresh, for example when someone adds a
	// QUARANTINED action to the policy outside Terraform.
	return warningDiags(guide.Warnings)
}

func resourceCooldownPolicyUpdate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	pc := m.(*util.ProviderConfig)
	workspace := util.RequiredString(d, "workspace")

	// Always send the whole body: the server keeps whatever a PUT omits.
	name := d.Get("name").(string)
	body := guideWrite{
		Name:      &name,
		Enabled:   d.Get("enabled").(bool),
		Variables: expandVariables(d),
	}
	// The planned value already honors lifecycle.ignore_changes, so prefer it.
	// An Optional+Computed "" can read back as the prior value or plan unknown,
	// so fall back to the raw config only to tell an explicit clear from unset.
	description := d.Get("description").(string)
	if plan := d.GetRawPlan(); plan.IsKnown() && !plan.IsNull() {
		if v := plan.GetAttr("description"); v.IsKnown() && !v.IsNull() {
			description = v.AsString()
		} else if configured, ok := configString(d, "description"); ok && configured == "" {
			description = ""
		}
	}
	setDescription(&body, description)

	saved, err := updateGuide(ctx, pc, workspace, d.Id(), body)
	if err != nil {
		return diag.Errorf("updating cooldown policy %q in workspace %q: %s", d.Id(), workspace, formatError(err))
	}
	setSavedState(d, saved, body.Enabled)
	return warningDiags(saved.Warnings)
}

func resourceCooldownPolicyDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	pc := m.(*util.ProviderConfig)
	workspace := util.RequiredString(d, "workspace")

	_, err := pc.V2ApiClient.Workspaces.WorkspacesPoliciesDestroy(ctx, d.Id(), workspace)
	if err != nil && !apierrors.IsNotFound(err) {
		return diag.Errorf("deleting cooldown policy %q in workspace %q: %s", d.Id(), workspace, util.FormatV2APIError(err))
	}
	return nil
}

// configString returns a string attribute as written in config, and false if
// it isn't set there or isn't known yet. Unlike d.Get, it tells "" apart from
// unset.
func configString(d *schema.ResourceData, attr string) (string, bool) {
	raw := d.GetRawConfig()
	if raw.IsNull() || !raw.IsKnown() {
		return "", false
	}
	v := raw.GetAttr(attr)
	if !v.IsKnown() || v.IsNull() {
		return "", false
	}
	return v.AsString(), true
}

// setDescription maps an empty description to null, which is how the API
// stores "no description"; it rejects an empty string.
func setDescription(body *guideWrite, description string) {
	if description == "" {
		body.DescriptionNull = true
		return
	}
	body.Description = &description
}

func readErrorDiags(workspace, slugPerm string, err error) diag.Diagnostics {
	summary := fmt.Sprintf("reading cooldown policy %q in workspace %q: %s", slugPerm, workspace, formatError(err))
	// A 409 is either guide_read_conflict or index_policy_exists. The body
	// carries no code for either, but the detail says which.
	if statusCode(err) == http.StatusConflict {
		return diag.Diagnostics{{
			Severity: diag.Error,
			Summary:  summary,
			Detail: "If the policy's Rego was changed outside the cooldown guide, its settings can't be read back. " +
				"Restore the policy in the Cloudsmith UI, or remove it from state with `terraform state rm` " +
				"and manage it with cloudsmith_policy instead.",
		}}
	}
	return diag.Diagnostics{{Severity: diag.Error, Summary: summary}}
}

func warningDiags(warnings []guideWarning) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, w := range warnings {
		// Fall back to the code, then a generic headline, so a warning whose
		// message is empty never renders a blank summary.
		summary := w.Message
		if summary == "" {
			summary = w.Code
		}
		if summary == "" {
			summary = "cooldown policy warning"
		}
		detail := fmt.Sprintf("field: %s", w.Field)
		if w.Format != "" {
			detail += fmt.Sprintf(", format: %s", w.Format)
		}
		if w.Value != "" {
			detail += fmt.Sprintf(", value: %q", w.Value)
		}
		if w.Code != "" {
			detail += fmt.Sprintf(" (%s)", w.Code)
		}
		diags = append(diags, diag.Diagnostic{Severity: diag.Warning, Summary: summary, Detail: detail})
	}
	return diags
}

// setSavedState sets state from a create or update response, rather than
// reading the policy back. The API serves GETs from a read replica, so a read
// straight after a write can return the old policy, or a 404 for a new one.
// The settings were all sent in the request, so they are already in state;
// only the fields the server fills in are set here.
func setSavedState(d *schema.ResourceData, saved *guideSaved, enabled bool) {
	_ = d.Set("slug_perm", saved.SlugPerm)
	_ = d.Set("name", saved.Name)
	description := ""
	if saved.Description != nil {
		description = *saved.Description
	}
	_ = d.Set("description", description)
	if saved.Enabled != nil {
		enabled = *saved.Enabled
	}
	_ = d.Set("enabled", enabled)
	_ = d.Set("has_hide_action", saved.HasHideAction)
}

func expandVariables(d *schema.ResourceData) guideVariables {
	vars := guideVariables{
		CooldownDays:          d.Get("cooldown_days").(int),
		IncludedFormats:       stringSet(d.Get("included_formats")),
		IncludedRepositories:  stringSet(d.Get("included_repositories")),
		ExcludedRepositories:  stringSet(d.Get("excluded_repositories")),
		IncludeCachedPackages: d.Get("include_cached_packages").(bool),
		ExemptPackagePrefixes: map[string][]string{},
		ExemptPackageNames:    map[string][]string{},
		ExemptPackageVersions: map[string]map[string][]string{},
	}
	for _, raw := range d.Get("exempt_package_prefixes").(*schema.Set).List() {
		block := raw.(map[string]interface{})
		format := block["format"].(string)
		vars.ExemptPackagePrefixes[format] = mergeStrings(vars.ExemptPackagePrefixes[format], stringSet(block["prefixes"]))
	}
	for _, raw := range d.Get("exempt_package_names").(*schema.Set).List() {
		block := raw.(map[string]interface{})
		format := block["format"].(string)
		vars.ExemptPackageNames[format] = mergeStrings(vars.ExemptPackageNames[format], stringSet(block["names"]))
	}
	for _, raw := range d.Get("exempt_package_versions").(*schema.Set).List() {
		block := raw.(map[string]interface{})
		format := block["format"].(string)
		if vars.ExemptPackageVersions[format] == nil {
			vars.ExemptPackageVersions[format] = map[string][]string{}
		}
		pkg := block["package"].(string)
		vars.ExemptPackageVersions[format][pkg] = mergeStrings(vars.ExemptPackageVersions[format][pkg], stringSet(block["versions"]))
	}
	return vars
}

// flattenVariables skips exemption lists that are empty. The API accepts
// {"npm": []}, which exempts nothing, the same as leaving npm out, but a block
// with an empty list can't be written in config, so keeping it would leave a
// diff that apply can't clear.
func flattenVariables(d *schema.ResourceData, vars guideVariables) {
	_ = d.Set("cooldown_days", vars.CooldownDays)
	_ = d.Set("included_formats", vars.IncludedFormats)
	_ = d.Set("included_repositories", vars.IncludedRepositories)
	_ = d.Set("excluded_repositories", vars.ExcludedRepositories)
	_ = d.Set("include_cached_packages", vars.IncludeCachedPackages)

	prefixes := []interface{}{}
	for _, format := range sortedKeys(vars.ExemptPackagePrefixes) {
		if len(vars.ExemptPackagePrefixes[format]) == 0 {
			continue
		}
		prefixes = append(prefixes, map[string]interface{}{
			"format": format, "prefixes": vars.ExemptPackagePrefixes[format],
		})
	}
	_ = d.Set("exempt_package_prefixes", prefixes)

	names := []interface{}{}
	for _, format := range sortedKeys(vars.ExemptPackageNames) {
		if len(vars.ExemptPackageNames[format]) == 0 {
			continue
		}
		names = append(names, map[string]interface{}{
			"format": format, "names": vars.ExemptPackageNames[format],
		})
	}
	_ = d.Set("exempt_package_names", names)

	versions := []interface{}{}
	for _, format := range sortedKeys(vars.ExemptPackageVersions) {
		packages := vars.ExemptPackageVersions[format]
		for _, pkg := range sortedKeys(packages) {
			if len(packages[pkg]) == 0 {
				continue
			}
			versions = append(versions, map[string]interface{}{
				"format": format, "package": pkg, "versions": packages[pkg],
			})
		}
	}
	_ = d.Set("exempt_package_versions", versions)
}

// stringSet returns a set's strings sorted, and never nil: a nil slice would
// encode as null rather than [].
func stringSet(raw interface{}) []string {
	out := []string{}
	if set, ok := raw.(*schema.Set); ok {
		for _, v := range set.List() {
			out = append(out, v.(string))
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// mergeStrings returns the sorted, de-duplicated union of a and b. Two
// exemption blocks that resolve to the same key combine their values instead
// of one silently overwriting the other, which can happen when the format (or
// package) is only known at apply time and so escapes the plan-time duplicate
// check.
func mergeStrings(a, b []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// rejectDuplicateExemptions stops two blocks from targeting the same format
// (or format and package). The API holds one list per key, so the blocks
// would be merged on write and read back as one, leaving a permanent diff.
func rejectDuplicateExemptions(_ context.Context, diff *schema.ResourceDiff, _ interface{}) error {
	checks := []struct {
		attr string
		key  func(map[string]interface{}) string
		desc string
	}{
		{"exempt_package_prefixes", formatKey, "format"},
		{"exempt_package_names", formatKey, "format"},
		{"exempt_package_versions", func(b map[string]interface{}) string {
			return fmt.Sprintf("%v %q", formatKey(b), b["package"])
		}, "format and package"},
	}
	for _, c := range checks {
		seen := map[string]bool{}
		for _, raw := range diff.Get(c.attr).(*schema.Set).List() {
			block := raw.(map[string]interface{})
			if block["format"] == "" || (c.attr == "exempt_package_versions" && block["package"] == "") {
				// Not known until apply (an empty value fails validation).
				continue
			}
			key := c.key(block)
			if seen[key] {
				return fmt.Errorf("%s: %s %s appears in more than one block; put all its values in one block", c.attr, c.desc, key)
			}
			seen[key] = true
		}
	}
	return rejectRedundantVersions(diff)
}

// rejectRedundantVersions stops a version exemption that an all-versions name
// exemption already covers for the same format and package, which the API
// rejects at apply. A package with the same name in another format is allowed.
func rejectRedundantVersions(diff *schema.ResourceDiff) error {
	allVersions := map[[2]string]bool{}
	for _, raw := range diff.Get("exempt_package_names").(*schema.Set).List() {
		block := raw.(map[string]interface{})
		format := block["format"].(string)
		for _, name := range stringSet(block["names"]) {
			if format != "" && name != "" {
				allVersions[[2]string{format, name}] = true
			}
		}
	}
	for _, raw := range diff.Get("exempt_package_versions").(*schema.Set).List() {
		block := raw.(map[string]interface{})
		format, name := block["format"].(string), block["package"].(string)
		if allVersions[[2]string{format, name}] {
			return fmt.Errorf("all versions of %s package %q are already exempt; remove the version block or the all-versions exemption", format, name)
		}
	}
	return nil
}

// planClearedDescription plans `description = ""` as a change. The SDK reads
// an empty string the same as an unset Optional+Computed attribute, so
// without this the description could never be cleared after create. It reads
// the planned value, not the raw config, so a description kept by
// ignore_changes is not forced to clear.
func planClearedDescription(_ context.Context, diff *schema.ResourceDiff, _ interface{}) error {
	if diff.Id() == "" {
		return nil
	}
	plan := diff.GetRawPlan()
	if !plan.IsKnown() || plan.IsNull() {
		return nil
	}
	v := plan.GetAttr("description")
	if !v.IsKnown() || v.IsNull() || v.AsString() != "" {
		return nil
	}
	if old, _ := diff.GetChange("description"); old.(string) != "" {
		return diff.SetNew("description", "")
	}
	return nil
}

// restoreHideAction plans an update when the policy's HIDDEN action was
// removed outside Terraform, since an update adds it back. Without the
// action the policy matches packages but hides none of them.
func restoreHideAction(_ context.Context, diff *schema.ResourceDiff, _ interface{}) error {
	if diff.Id() == "" {
		return nil
	}
	if old, _ := diff.GetChange("has_hide_action"); !old.(bool) {
		return diff.SetNew("has_hide_action", true)
	}
	return nil
}

func formatKey(block map[string]interface{}) string {
	return fmt.Sprintf("%q", block["format"])
}

// stringSetSchema builds a set-of-strings attribute whose elements must be
// non-empty. included_formats, whose elements are a fixed enum, builds its own
// schema instead.
func stringSetSchema(description string, required bool) *schema.Schema {
	s := &schema.Schema{
		Type:        schema.TypeSet,
		Description: description,
		Elem: &schema.Schema{
			Type:         schema.TypeString,
			ValidateFunc: validation.StringIsNotEmpty,
		},
	}
	if required {
		s.Required = true
		s.MinItems = 1
	} else {
		s.Optional = true
	}
	return s
}

// repositorySetSchema is stringSetSchema whose elements must be repository
// slugs: a path, a leading hyphen or a slug over 50 characters is rejected at
// plan time instead of at apply. It applies only to the repository lists, so
// package prefixes such as `@acme/` keep their slash.
func repositorySetSchema(description string) *schema.Schema {
	s := stringSetSchema(description, false)
	s.Elem = &schema.Schema{
		Type: schema.TypeString,
		ValidateFunc: validation.StringMatch(
			regexp.MustCompile("^[a-z0-9_][a-z0-9_-]{0,49}$"),
			"Use a repository slug of 1 to 50 lowercase letters, digits, underscores or hyphens. It cannot start with a hyphen.",
		),
	}
	return s
}

func exemptionSchema(description, listAttr, listDescription string, byPackage bool) *schema.Schema {
	block := map[string]*schema.Schema{
		"format": {
			Type:         schema.TypeString,
			Description:  "The package format the exemption applies to. One of " + cooldownFormatList + ".",
			Required:     true,
			ValidateFunc: validation.StringInSlice(cooldownFormats, false),
		},
		listAttr: stringSetSchema(listDescription, true),
	}
	if byPackage {
		block["package"] = &schema.Schema{
			Type:         schema.TypeString,
			Description:  "The package name. Maven names are `group:artifact` coordinates.",
			Required:     true,
			ValidateFunc: validation.StringIsNotEmpty,
		}
	}
	return &schema.Schema{
		Type:        schema.TypeSet,
		Description: description,
		Optional:    true,
		Elem:        &schema.Resource{Schema: block},
	}
}

//nolint:funlen
func ResourceCooldownPolicy() *schema.Resource {
	// The API trims outer whitespace from name and description, so a value with
	// leading or trailing spaces would otherwise re-plan on every refresh. Empty
	// values are left to the description-clearing logic.
	trimmed := func(_ string, old, next string, _ *schema.ResourceData) bool {
		return old == strings.TrimSpace(next) && old != ""
	}
	return &schema.Resource{
		Description: "Manages a cooldown policy, which hides newly published packages for a set number of days. " +
			"You set the policy's options here instead of writing Rego, and Cloudsmith adds the action that hides matching packages. " +
			"A workspace can have one cooldown policy. To create and manage a cooldown policy, you must have access to policy as code in your workspace.",

		CreateContext: resourceCooldownPolicyCreate,
		ReadContext:   resourceCooldownPolicyRead,
		UpdateContext: resourceCooldownPolicyUpdate,
		DeleteContext: resourceCooldownPolicyDelete,
		CustomizeDiff: customdiff.All(rejectDuplicateExemptions, planClearedDescription, restoreHideAction),

		Importer: &schema.ResourceImporter{
			StateContext: importCooldownPolicy,
		},

		Schema: map[string]*schema.Schema{
			"workspace": {
				Type:         schema.TypeString,
				Description:  "Workspace the policy belongs to.",
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringIsNotEmpty,
			},
			"name": {
				Type:             schema.TypeString,
				Description:      "The name of the policy. Defaults to `Cooldown period` when omitted.",
				Optional:         true,
				Computed:         true,
				DiffSuppressFunc: trimmed,
				ValidateFunc:     validation.StringIsNotEmpty,
			},
			"description": {
				Type:             schema.TypeString,
				Description:      "The description of the policy. Defaults to the API's standard description; set it to `\"\"` for none.",
				Optional:         true,
				Computed:         true,
				DiffSuppressFunc: trimmed,
			},
			"enabled": {
				Type:        schema.TypeBool,
				Description: "If true, the policy is enabled.",
				Optional:    true,
				Default:     true,
			},
			"cooldown_days": {
				Type:         schema.TypeInt,
				Description:  "Packages published within this many days are held in cooldown. Minimum 1.",
				Required:     true,
				ValidateFunc: validation.IntAtLeast(minCooldownDays),
			},
			"included_formats": {
				Type:        schema.TypeSet,
				Description: "Package formats the cooldown applies to: one or more of " + cooldownFormatList + ". At least one is required.",
				Required:    true,
				MinItems:    1,
				Elem: &schema.Schema{
					Type:         schema.TypeString,
					ValidateFunc: validation.StringInSlice(cooldownFormats, false),
				},
			},
			"included_repositories": repositorySetSchema(
				"Slugs of repositories the cooldown is limited to. Empty means all repositories.",
			),
			"excluded_repositories": repositorySetSchema(
				"Slugs of repositories exempt from the cooldown.",
			),
			"include_cached_packages": {
				Type: schema.TypeBool,
				Description: "If true, packages already cached in the workspace, including direct uploads, are also held in cooldown. " +
					"Packages not yet cached are always held.",
				Optional: true,
				Default:  false,
			},
			"exempt_package_prefixes": exemptionSchema(
				"Package name prefixes exempt from the cooldown, one block per format.",
				"prefixes", "The name prefixes, such as `@acme/`.", false,
			),
			"exempt_package_names": exemptionSchema(
				"Exact package names exempt from the cooldown in every version, one block per format.",
				"names", "The exact package names. Maven names are `group:artifact` coordinates.", false,
			),
			"exempt_package_versions": exemptionSchema(
				"Exact package versions exempt from the cooldown, one block per format and package.",
				"versions", "The exempt versions.", true,
			),
			"slug_perm": {
				Type:        schema.TypeString,
				Description: "The policy's unique permanent slug.",
				Computed:    true,
			},
			"has_hide_action": {
				Type: schema.TypeBool,
				Description: "Whether the policy has the action that hides matching packages. " +
					"If the action is removed outside Terraform, the next plan shows an update that adds it back. " +
					"The resource always keeps this action. To use a different action, manage the policy with " +
					"`cloudsmith_policy` and `cloudsmith_policy_action` instead.",
				Computed: true,
			},
		},
	}
}
