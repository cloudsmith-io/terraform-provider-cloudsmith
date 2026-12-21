// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown

// This file wraps the cloudsmith-go-v2 cooldown guide operations and converts
// between the SDK's models and the package's own types, so the resource code
// doesn't depend on the generated shapes.

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudsmith-io/cloudsmith-go-v2/models/apierrors"
	"github.com/cloudsmith-io/cloudsmith-go-v2/models/components"
	"github.com/cloudsmith-io/cloudsmith-go-v2/models/operations"
	"github.com/cloudsmith-io/cloudsmith-go-v2/optionalnullable"
	"github.com/cloudsmith-io/cloudsmith-go-v2/retry"

	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/util"
)

// errEmptyResponse is returned when a guide call succeeds but carries no body.
var errEmptyResponse = errors.New("the server returned an empty response")

// guideVariables is the variables object of the guide body.
type guideVariables struct {
	CooldownDays          int
	IncludedFormats       []string
	IncludedRepositories  []string
	ExcludedRepositories  []string
	IncludeCachedPackages bool
	ExemptPackagePrefixes map[string][]string
	ExemptPackageNames    map[string][]string
	ExemptPackageVersions map[string]map[string][]string
}

// guideRead is the GET body. A PUT accepts the same body without
// HasHideAction and Warnings.
type guideRead struct {
	Name        string
	Description *string
	Enabled     bool
	Variables   guideVariables
	// HasHideAction is false when the policy's HIDDEN action was removed. An
	// update adds it back.
	HasHideAction bool
	// Warnings flags each set-state action other than HIDDEN.
	Warnings []guideWarning
}

// guideWrite is a POST or PUT body. Name and description are pointers so a
// create can leave them to the server's defaults; DescriptionNull sends an
// explicit null, which clears the description.
type guideWrite struct {
	Name            *string
	Description     *string
	DescriptionNull bool
	Enabled         bool
	Variables       guideVariables
}

type guideWarning struct {
	Field   string
	Format  string
	Value   string
	Code    string
	Message string
}

// guideSaved is the part of the POST and PUT response the resource uses.
type guideSaved struct {
	SlugPerm    string
	Name        string
	Description *string
	// Enabled is nil if the response leaves it out.
	Enabled       *bool
	HasHideAction bool
	Warnings      []guideWarning
}

func createGuide(ctx context.Context, pc *util.ProviderConfig, workspace string, body guideWrite) (*guideSaved, error) {
	vars := body.Variables
	req := components.CooldownGuide{
		Name:        body.Name,
		Description: body.description(),
		Enabled:     &body.Enabled,
		Variables: components.CooldownVariables{
			CooldownDays:          int64(vars.CooldownDays),
			IncludedFormats:       toFormats(vars.IncludedFormats),
			IncludedRepositories:  nonNil(vars.IncludedRepositories),
			ExcludedRepositories:  nonNil(vars.ExcludedRepositories),
			IncludeCachedPackages: &vars.IncludeCachedPackages,
			ExemptPackagePrefixes: nonNilMap(vars.ExemptPackagePrefixes),
			ExemptPackageNames:    nonNilMap(vars.ExemptPackageNames),
			ExemptPackageVersions: nonNilNested(vars.ExemptPackageVersions),
		},
	}
	// No retries: if a create commits but its response is lost (say, a proxy
	// returns 502), a retry would hit the policy it just made and fail with
	// index_policy_exists, leaving that policy outside Terraform's state.
	resp, err := pc.V2ApiClient.Workspaces.WorkspacesPoliciesGuidesCooldownCreate(
		ctx, workspace, req, operations.WithRetries(retry.Config{Strategy: "none"}),
	)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.PolicyGuideResponse == nil {
		return nil, errEmptyResponse
	}
	return toSaved(resp.PolicyGuideResponse), nil
}

func readGuide(ctx context.Context, pc *util.ProviderConfig, workspace, slugPerm string) (*guideRead, error) {
	resp, err := pc.V2ApiClient.Workspaces.WorkspacesPoliciesGuidesCooldownRead(ctx, slugPerm, workspace)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.CooldownGuideRead == nil {
		return nil, errEmptyResponse
	}
	g := resp.CooldownGuideRead
	v := g.Variables
	return &guideRead{
		Name:          g.Name,
		Description:   g.Description,
		Enabled:       g.Enabled,
		HasHideAction: g.HasHideAction,
		Warnings:      toWarnings(g.Warnings),
		Variables: guideVariables{
			CooldownDays:          int(v.CooldownDays),
			IncludedFormats:       fromFormats(v.IncludedFormats),
			IncludedRepositories:  nonNil(v.IncludedRepositories),
			ExcludedRepositories:  nonNil(v.ExcludedRepositories),
			IncludeCachedPackages: v.IncludeCachedPackages,
			ExemptPackagePrefixes: nonNilMap(v.ExemptPackagePrefixes),
			ExemptPackageNames:    nonNilMap(v.ExemptPackageNames),
			ExemptPackageVersions: nonNilNested(v.ExemptPackageVersions),
		},
	}, nil
}

func updateGuide(ctx context.Context, pc *util.ProviderConfig, workspace, slugPerm string, body guideWrite) (*guideSaved, error) {
	// Every variable is set, empty or not: the server keeps whatever a PUT
	// omits. The SDK's omitzero tags drop nil slices and maps but not empty
	// ones, hence nonNil.
	vars := body.Variables
	days := int64(vars.CooldownDays)
	req := &components.CooldownGuideUpdate{
		Name:        body.Name,
		Description: body.description(),
		Enabled:     &body.Enabled,
		Variables: &components.CooldownVariablesUpdate{
			CooldownDays:          &days,
			IncludedFormats:       toFormats(vars.IncludedFormats),
			IncludedRepositories:  nonNil(vars.IncludedRepositories),
			ExcludedRepositories:  nonNil(vars.ExcludedRepositories),
			IncludeCachedPackages: &vars.IncludeCachedPackages,
			ExemptPackagePrefixes: nonNilMap(vars.ExemptPackagePrefixes),
			ExemptPackageNames:    nonNilMap(vars.ExemptPackageNames),
			ExemptPackageVersions: nonNilNested(vars.ExemptPackageVersions),
		},
	}
	resp, err := pc.V2ApiClient.Workspaces.WorkspacesPoliciesGuidesCooldownUpdate(ctx, slugPerm, workspace, req)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.PolicyGuideResponse == nil {
		return nil, errEmptyResponse
	}
	return toSaved(resp.PolicyGuideResponse), nil
}

func (w guideWrite) description() optionalnullable.OptionalNullable[string] {
	switch {
	case w.DescriptionNull:
		return optionalnullable.From[string](nil)
	case w.Description != nil:
		return optionalnullable.From(w.Description)
	default:
		return nil
	}
}

func toSaved(p *components.PolicyGuideResponse) *guideSaved {
	saved := &guideSaved{
		SlugPerm: p.SlugPerm,
		Name:     p.Name,
		Enabled:  p.Enabled,
		Warnings: toWarnings(p.Warnings),
	}
	if description, ok := p.Description.Get(); ok {
		saved.Description = description
	}
	for _, action := range p.Actions {
		if a := action.SetPackageStatePolicyActionTyped; a != nil && a.PackageState == components.PackageStateEnumHidden {
			saved.HasHideAction = true
		}
	}
	return saved
}

func toWarnings(in []components.GuideWarning) []guideWarning {
	var out []guideWarning
	for _, w := range in {
		format := ""
		if w.Format != nil {
			format = *w.Format
		}
		out = append(out, guideWarning{
			Field: w.Field, Format: format, Value: w.Value, Code: w.Code, Message: w.Message,
		})
	}
	return out
}

// statusCode returns the HTTP status of an SDK error. The SDK's own
// apierrors.IsNotFound only checks *APIError, but these operations return a
// declared 404 or 409 as *ErrorDetail.
func statusCode(err error) int {
	var detail *apierrors.ErrorDetail
	if errors.As(err, &detail) && detail.HTTPMeta.Response != nil {
		return detail.HTTPMeta.Response.StatusCode
	}
	var apiErr *apierrors.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	var validation *apierrors.ResponseValidationError
	if errors.As(err, &validation) {
		return validation.StatusCode
	}
	return 0
}

// formatError renders an SDK error as its API detail where there is one.
func formatError(err error) error {
	return fmt.Errorf("%w", util.FormatV2APIError(err))
}

func toFormats(in []string) []components.CooldownFormatEnum {
	out := make([]components.CooldownFormatEnum, 0, len(in))
	for _, f := range in {
		out = append(out, components.CooldownFormatEnum(f))
	}
	return out
}

func fromFormats(in []components.CooldownFormatEnum) []string {
	out := make([]string, 0, len(in))
	for _, f := range in {
		out = append(out, string(f))
	}
	return out
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilMap(in map[string][]string) map[string][]string {
	if in == nil {
		return map[string][]string{}
	}
	return in
}

func nonNilNested(in map[string]map[string][]string) map[string]map[string][]string {
	if in == nil {
		return map[string]map[string][]string{}
	}
	return in
}
