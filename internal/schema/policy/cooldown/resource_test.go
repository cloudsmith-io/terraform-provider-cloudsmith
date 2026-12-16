// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"

	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/acctest"
	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/schema/policy/cooldown"
)

// TestAccCooldownPolicy_lifecycle runs against a real API. It is not parallel:
// a workspace can hold only one index-applicable policy, so two cooldown tests
// in the same workspace would conflict. The workspace in CLOUDSMITH_NAMESPACE
// needs index controls enabled and no existing cooldown policy.
func TestAccCooldownPolicy_lifecycle(t *testing.T) {
	workspace := os.Getenv("CLOUDSMITH_NAMESPACE")
	var slugPerm string

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { acctest.TestAccPreCheck(t) },
		Providers:    acctest.TestAccProviders,
		CheckDestroy: acctest.TestAccPolicyCheckDestroy(resourceAddr),
		Steps: []resource.TestStep{
			{
				Config: testAccCooldownPolicyConfigFull(workspace),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceAddr, "slug_perm"),
					resource.TestCheckResourceAttr(resourceAddr, "name", "TF Acc cooldown"),
					resource.TestCheckResourceAttr(resourceAddr, "cooldown_days", "14"),
					resource.TestCheckResourceAttr(resourceAddr, "included_formats.#", "2"),
					resource.TestCheckResourceAttr(resourceAddr, "include_cached_packages", "true"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_prefixes.#", "1"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_names.#", "1"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_versions.#", "2"),
					func(s *terraform.State) error {
						slugPerm = s.RootModule().Resources[resourceAddr].Primary.ID
						return nil
					},
				),
			},
			{
				// Removing the optional settings from config clears them on
				// the server.
				Config: testAccCooldownPolicyConfigMinimal(workspace),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceAddr, "included_repositories.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "excluded_repositories.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "include_cached_packages", "false"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_prefixes.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_names.#", "0"),
					resource.TestCheckResourceAttr(resourceAddr, "exempt_package_versions.#", "0"),
				),
			},
			{
				// An edit made outside Terraform shows up in the plan.
				PreConfig: func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					pc := acctest.TestAccAPIClient(t)
					if err := cooldown.SetCooldownDays(ctx, pc, workspace, slugPerm, 30); err != nil {
						t.Fatalf("editing policy outside Terraform: %v", err)
					}
				},
				Config:             testAccCooldownPolicyConfigMinimal(workspace),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// And apply reverts it.
				Config: testAccCooldownPolicyConfigMinimal(workspace),
				Check: func(*terraform.State) error {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					days, err := cooldown.ReadCooldownDays(ctx, acctest.TestAccAPIClient(t), workspace, slugPerm)
					if err != nil {
						return err
					}
					if days != 7 {
						return fmt.Errorf("cooldown_days on the server = %d, want 7", days)
					}
					return nil
				},
			},
			{
				ResourceName:      resourceAddr,
				ImportState:       true,
				ImportStateIdFunc: func(*terraform.State) (string, error) { return workspace + "." + slugPerm, nil },
				ImportStateVerify: true,
			},
		},
	})
}

func testAccCooldownPolicyConfigFull(workspace string) string {
	return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace               = %q
  name                    = "TF Acc cooldown"
  description             = "Created by the Terraform acceptance tests"
  enabled                 = false
  cooldown_days           = 14
  included_formats        = ["npm", "python"]
  included_repositories   = ["tf-acc-repo-a", "tf-acc-repo-b"]
  excluded_repositories   = ["tf-acc-internal"]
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
    versions = ["4.17.21"]
  }

  exempt_package_versions {
    format   = "python"
    package  = "requests"
    versions = ["2.32.3", "2.32.2"]
  }
}
`, workspace)
}

func testAccCooldownPolicyConfigMinimal(workspace string) string {
	return fmt.Sprintf(`
resource "cloudsmith_cooldown_policy" "test" {
  workspace        = %q
  name             = "TF Acc cooldown"
  enabled          = false
  cooldown_days    = 7
  included_formats = ["npm"]
}
`, workspace)
}
