// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudsmith-io/cloudsmith-go-v2/models/operations"

	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/util"
)

// ReadCooldownDays returns the policy's cooldown_days as the API holds it.
func ReadCooldownDays(ctx context.Context, pc *util.ProviderConfig, workspace, slugPerm string) (int, error) {
	guide, err := readGuide(ctx, pc, workspace, slugPerm)
	if err != nil {
		return 0, err
	}
	return guide.Variables.CooldownDays, nil
}

// SetCooldownDays changes the policy's cooldown_days behind Terraform's back,
// the way an edit in the UI would.
func SetCooldownDays(ctx context.Context, pc *util.ProviderConfig, workspace, slugPerm string, days int) error {
	guide, err := readGuide(ctx, pc, workspace, slugPerm)
	if err != nil {
		return err
	}
	body := guideWrite{Name: &guide.Name, Enabled: guide.Enabled, Variables: guide.Variables}
	body.Variables.CooldownDays = days
	if guide.Description == nil {
		body.DescriptionNull = true
	} else {
		body.Description = guide.Description
	}
	_, err = updateGuide(ctx, pc, workspace, slugPerm, body)
	return err
}

// FindCooldownPolicy returns the slug_perm of the workspace's cooldown policy,
// or "" if it has none. A workspace holds one index-applicable policy, so the
// acceptance test can't create its own while one exists.
func FindCooldownPolicy(ctx context.Context, pc *util.ProviderConfig, workspace string) (string, error) {
	resp, err := pc.V2ApiClient.Workspaces.WorkspacesPoliciesList(ctx, operations.WorkspacesPoliciesListRequest{
		Workspace: workspace,
		Page:      1,
	})
	for err == nil && resp != nil && resp.PaginatedPolicyList != nil {
		for _, policy := range resp.PaginatedPolicyList.Results {
			// Only a cooldown policy's Rego declares this, so most policies
			// skip the guide read below.
			if !strings.Contains(policy.Rego, "within_past_days") {
				continue
			}
			_, readErr := readGuide(ctx, pc, workspace, policy.SlugPerm)
			if readErr == nil {
				return policy.SlugPerm, nil
			}
			// 409: cooldown-like Rego the guide can't read. 404: index
			// controls are off, which the test's own create would report.
			if code := statusCode(readErr); code != http.StatusConflict && code != http.StatusNotFound {
				return "", readErr
			}
		}
		if resp.Next == nil {
			return "", nil
		}
		resp, err = resp.Next()
	}
	return "", err
}
