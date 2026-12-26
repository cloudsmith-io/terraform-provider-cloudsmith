# Changelog

## Unreleased

### Added

* **resource:** Add `cloudsmith_cooldown_policy`, which manages a cooldown policy from its settings (cooldown days, formats, repositories and exemptions) instead of Rego. Cloudsmith adds the action that hides matching packages. The workspace needs index controls enabled, and it can have one cooldown policy. If the hide action is removed outside Terraform, the next plan adds it back, and plans show a warning when the policy has another set-state action, such as QUARANTINED.
* **resource:** `cloudsmith_repository_upstream` supports AI skills upstreams from GitHub with `upstream_type = "skills"`. The optional `contents` attribute sets the package types that the upstream indexes: `Skills`, `Plugins`, or `Skills and plugins`. If you leave it unset, Cloudsmith uses `Skills and plugins`.
* **resource:** `cloudsmith_repository` and the `cloudsmith_repository` data source support `skills_versioning`, which controls how Cloudsmith versions skills from GitHub upstreams. Valid values are `SEMANTIC_VERSION_WITH_COMMIT_SHA_FALLBACK` (the default) and `STRICT_SEMANTIC_VERSION`.
* **provider:** OIDC authentication for HCP Terraform (Terraform Cloud). Enable it with an `oidc` block or `CLOUDSMITH_USE_OIDC=true`; the provider reads the workspace's workload identity token, exchanges it for a Cloudsmith token, refreshes that token before expiry, and retries once on 401. No `local-exec` or `external` data source needed. Other CI platforms are not supported yet. ([#128](https://github.com/cloudsmith-io/terraform-provider-cloudsmith/issues/128))
* **resource:** Add an `enabled` toggle to the SAML Group Sync resource.
* **resource:** Retention rules can now be managed as a `retention_rule` block on `cloudsmith_repository`. A repository accepts at most one block, applied via the retention partial update (PATCH) endpoint, and removing the block disables retention. Use of the standalone `cloudsmith_repository_retention_rule` resource is discouraged, as multiple instances can target the same repository and clobber each other.

### Fixed

* **data-source:** `cloudsmith_package` with `download = true` sends a JWT credential, such as an OIDC-exchanged token or a SAML token, to the download domain (`dl.cloudsmith.io` or a custom download domain) as `Authorization: Bearer`. Before, it sent every credential as `Authorization: Token`, so the package lookup succeeded and the download returned a 401. API keys are still sent as `Token`. With OIDC, a download that returns a 401 now discards that token and retries once with a freshly exchanged one, as API requests already did. ([#321](https://github.com/cloudsmith-io/terraform-provider-cloudsmith/issues/321))
* **resource:** `cloudsmith_api_key_rule` supports `enforce_refresh` again. Cloudsmith restored automatic API key rotation, so the setting is no longer deprecated, `true` is accepted, and it is sent to the API on create and update. Omitting it leaves the rule's current setting unchanged.
* **docs:** Add a description and example usage for `cloudsmith_api_key_rule`.
* **resource:** `cloudsmith_package_deny_policy` ignores a difference in letter case in `package_query`. Cloudsmith stores the query in lowercase. Before, a query with capitals such as `format:npm AND name:^Example` showed an in-place update on every plan.

## v0.0.90

### Breaking changes

* **resource:** A change to `name` on `cloudsmith_repository` now replaces the repository. Cloudsmith does not support a rename after creation. A replacement deletes the repository and all of its packages, so check the plan before you apply it.

### Added

* **resource:** `cloudsmith_policy_action` supports the `block_package` policy action, which fails a matching package at first publish rather than acting on it afterwards. The block takes no arguments; set `precedence` on the resource itself. This also fixes reads of a policy that already carries a BlockPackage action, which previously failed with `unsupported policy action type UNKNOWN`. The action requires a workspace with the policy block action enabled.

### Fixed

* **provider:** The provider sends a JWT credential, such as a SAML token from `cloudsmith auth`, in the `Authorization: Bearer` header. Before, it sent every credential in `X-Api-Key`, and the API rejected SAML tokens with a 401. API keys still go in `X-Api-Key`.
* **resource:** `cloudsmith_repository_upstream` waits while Cloudsmith validates a new upstream. Before, the create failed with `was disabled during activation: Pending validation`.
