# Copyright Cloudsmith Ltd 2026
# SPDX-License-Identifier: MPL-2.0

# Import a cooldown policy as <workspace>.<policy_slug_perm>.
# Before applying, match the existing settings and review the Terraform plan.
# The defaults are enabled = true and include_cached_packages = false. For a
# disabled policy that covers cached packages, set enabled = false and
# include_cached_packages = true in the resource so the first apply makes no
# unintended change.
terraform import cloudsmith_cooldown_policy.cooldown my-workspace.abcdEFGH1234
