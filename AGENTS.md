# Contributor instructions

- Write all repository documentation, comments, examples, and diagnostics in US English.
- License original source under MPL-2.0. Preserve dependency licenses and notices, and review license compatibility before adding code or dependencies.
- Use Google's official Go SDK (`google.golang.org/api`), wrapped by `internal/workspace`, which owns retries, pacing and error messages. Nothing in `internal/provider` calls the SDK directly. Implement against Google's reference documentation; where the live API differs from it, follow the live API and say so in a dated comment.
- The archived `hashicorp/terraform-provider-googleworkspace` (MPL-2.0, SDKv2) is a reference for behavior only. Do not copy code from it or its forks.
- Manage configuration, not people. Users are read, never created, changed or deleted: that belongs to an identity provider or HR system, and passwords would end up in the state.
- Each API gets a token with only its own scope (`AuthConfig.httpClient`), because domain-wide delegation refuses a token when any one of its scopes is not authorized. A new API means a new service in `workspace.Client`, with its read-only scope for `read_only`.
- Every write goes through `do` with the right `callKind`. A create is never repeated after an error that may have hidden a success. After a write, `Settle` waits until reads show it: the Directory API is eventually consistent.
- The Policy API allows one request per second per customer, which Google does not raise. Every call to it goes through `policyPace`; do not add calls to it lightly.
- Google documents policy writes only for `settings/rule.*` and `settings/detector.*` (read 2026-12-10). Others work too, such as `settings/directory.workspace_resource_type_visibility`. Observed live on 2026-12-10: a patch replaces the whole value; creating a policy that exists for the same setting and target overwrites it; a missing policy answers 403, not 404; writes return a finished operation.
- Organizational unit IDs are `id:...` in every attribute. Convert at the API boundary (`orgUnitIDFrom`, `bareOrgUnitID`).
- Follow Terraform Plugin Framework plan/state consistency, import, and diagnostic conventions. Every resource needs a lifecycle test against the in-memory fake (`internal/provider/fake_google_test.go`). Mark what the fake assumes beyond the documentation, and correct it when a live test shows a difference.
- Destructive operations stay guarded: organizational units, groups and policies keep `deletion_protection = true` by default. A resource must never adopt something it did not create: refuse and point to `import`.
- Never expose credentials in diagnostics, logs, example files, or URLs. Test fixtures and examples use made-up IDs and `example.com` addresses, never values from a real account.
- Keep commits atomic and commit completed, verified work frequently. Run `make test` (and `make test-tofu`) before each code commit, and `make generate` when schema, examples or templates change. Configuration syntax in examples and tests must work on Terraform 1.5.7, the latest Terraform and the latest OpenTofu.
- Do not claim live Google Workspace verification from local fixtures. Real API tests require explicit opt-in (`TF_ACC`, `GOOGLEWORKSPACE_ACC_DOMAIN`, credentials) and an account made for tests. They create and delete objects named `tf-acc-*` and never touch anything else.
- Follow the Solcreek Gandi provider's OpenTofu Registry release layout. Preserve published version tags and the registered Solcreek signing identity.
