# Copyright Cloudsmith Ltd 2026
# SPDX-License-Identifier: MPL-2.0

resource "cloudsmith_cooldown_policy" "cooldown" {
  workspace        = "my-workspace"
  cooldown_days    = 14
  included_formats = ["maven", "npm", "python"]
  enabled          = true

  excluded_repositories = ["internal-tools"]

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
}
