// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

//nolint:testpackage
package packagedeny_test

import (
	"context"
	"fmt"
	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/acctest"
	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/schema/policy/packagedeny"
	"github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/util"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// create a baisc package deny policy function

func TestAccPackageDenyPolicy_basic(t *testing.T) {
	t.Parallel()

	// The API rejects a second deny policy with the same query, so a leftover policy must not block the next run.
	// Cloudsmith stores the query in lowercase. A query with capitals tests that the plan stays empty after apply.
	packageQuery := fmt.Sprintf("format:npm AND name:%s", strings.ToUpper(acctest.TestAccUniqueRepositoryName("tf-acc-deny")))

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { acctest.TestAccPreCheck(t) },
		Providers:    acctest.TestAccProviders,
		CheckDestroy: testAccPackageDenyPolicyCheckDestroy("cloudsmith_package_deny_policy.test"),
		Steps: []resource.TestStep{
			{
				Config: testAccPackageDenyPolicyConfigBasic(packageQuery),
				Check: resource.ComposeTestCheckFunc(
					testAccPackageDenyPolicyCheckExists("cloudsmith_package_deny_policy.test"),
					resource.TestCheckResourceAttr("cloudsmith_package_deny_policy.test", "namespace", os.Getenv("CLOUDSMITH_NAMESPACE")),
					resource.TestCheckResourceAttr("cloudsmith_package_deny_policy.test", "enabled", "true"),
					resource.TestCheckResourceAttr("cloudsmith_package_deny_policy.test", "name", "test-package-deny-policy-terraform-provider"),
					resource.TestCheckResourceAttrWith("cloudsmith_package_deny_policy.test", "package_query", func(value string) error {
						if !strings.EqualFold(value, packageQuery) {
							return fmt.Errorf("expected %q in any letter case, got %q", packageQuery, value)
						}
						return nil
					}),
				),
			},
		},
	})
}

// create a basic package deny policy config

func testAccPackageDenyPolicyConfigBasic(packageQuery string) string {
	return fmt.Sprintf(`
resource "cloudsmith_package_deny_policy" "test" {
  namespace = "%s"
  enabled = true
  name = "test-package-deny-policy-terraform-provider"
  package_query = "%s"
}
`, os.Getenv("CLOUDSMITH_NAMESPACE"), packageQuery)
}

// create a package deny policy check destroy function

func testAccPackageDenyPolicyCheckDestroy(name string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		resourceState, ok := s.RootModule().Resources[name]
		if !ok {
			return nil
		}

		if resourceState.Primary == nil || resourceState.Primary.ID == "" {
			return nil
		}

		client := acctest.TestAccProvider.Meta().(*util.ProviderConfig).APIClient

		_, _, err := client.OrgsApi.OrgsDenyPolicyRead(
			acctest.TestAccProvider.Meta().(*util.ProviderConfig).Auth,
			resourceState.Primary.Attributes["namespace"],
			resourceState.Primary.ID,
		).Execute()
		if err == nil {
			return fmt.Errorf("Package deny policy still exists")
		}

		return nil
	}
}

// create a package deny policy check exists function

func testAccPackageDenyPolicyCheckExists(name string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		resourceState, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("resource not found: %s", name)
		}

		if resourceState.Primary == nil || resourceState.Primary.ID == "" {
			return fmt.Errorf("resource id not set")
		}

		client := acctest.TestAccProvider.Meta().(*util.ProviderConfig).APIClient

		_, _, err := client.OrgsApi.OrgsDenyPolicyRead(
			acctest.TestAccProvider.Meta().(*util.ProviderConfig).Auth,
			resourceState.Primary.Attributes["namespace"],
			resourceState.Primary.ID,
		).Execute()
		if err != nil {
			return fmt.Errorf("Package deny policy does not exist")
		}

		return nil
	}
}

func TestPackageDenyPolicyIgnoresPackageQueryCase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		query      string
		wantUpdate bool
	}{
		{name: "same query", query: "format:npm and name:^example", wantUpdate: false},
		{name: "case only", query: "format:npm AND name:^Example", wantUpdate: false},
		{name: "different query", query: "format:npm AND name:^Other", wantUpdate: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := &terraform.InstanceState{
				ID: "policy-id",
				Attributes: map[string]string{
					"namespace":     "example-org",
					"enabled":       "true",
					"package_query": "format:npm and name:^example",
				},
			}
			config := terraform.NewResourceConfigRaw(map[string]interface{}{
				"namespace":     "example-org",
				"package_query": tc.query,
			})
			diff, err := packagedeny.PackageDenyPolicy().Diff(context.Background(), state, config, nil)
			if err != nil {
				t.Fatal(err)
			}
			if gotUpdate := !diff.Empty(); gotUpdate != tc.wantUpdate {
				t.Fatalf("expected update %t for %q, got %t", tc.wantUpdate, tc.query, gotUpdate)
			}
		})
	}
}
