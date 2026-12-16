// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown

import (
	"context"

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
