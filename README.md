<a href="https://terraform.io">
    <img src=".github/tf.svg" alt="Terraform logo" title="Terraform" align="left" height="50" />
</a>
<a href="https://opentofu.org">
    <picture>
        <source media="(prefers-color-scheme: dark)" srcset=".github/opentofu-dark.svg" />
        <img src=".github/opentofu-light.svg" alt="OpenTofu logo" title="OpenTofu" align="left" height="50" />
    </picture>
</a>


# Terraform / OpenTofu Provider for Google Workspace

A provider for the configuration of Google Workspace and Cloud Identity:
organizational units, groups with their settings and members, administrator
roles, and the policies of the Cloud Identity Policy API. It is written from
scratch on the Terraform Plugin Framework and Google's official Go SDK.
HashiCorp's provider of the same name was archived on 2025-06-30.

> [!NOTE]
> This is an **unofficial, community-maintained** provider. It is **not**
> affiliated with, endorsed by, or supported by Google or HashiCorp.

> [!WARNING]
> **Early release.** Organizational units, groups, their settings and members, and
> a policy passed acceptance tests against a live Business Standard account on
> 2026-12-10. **Not verified live:** `googleworkspace_role_assignment`, the
> `roles`, `user` and `group` data sources, changing the role of a user in a
> group, and data protection rules and detectors. Try those on a test account first.

## Usage

```hcl
terraform {
  required_providers {
    googleworkspace = {
      source = "registry.opentofu.org/solcreek/googleworkspace"
    }
  }
}

provider "googleworkspace" {
  impersonate_service_account = "workspace-iac@my-project.iam.gserviceaccount.com"
  subject                     = "admin@example.com"
}

resource "googleworkspace_group" "engineering" {
  email = "engineering@example.com"
  name  = "Engineering"
}

resource "googleworkspace_group_settings" "engineering" {
  email                  = googleworkspace_group.engineering.email
  who_can_join           = "INVITED_CAN_JOIN"
  allow_external_members = false
}
```

Authentication, scopes and how each resource behaves: [docs/](docs/index.md).

### Exporting settings and detecting drift

Most settings of Gmail, Drive, Calendar and other services can be read through
the Policy API, but few of them written. With `read_only = true` the provider asks for
read-only scopes and refuses every change:

```hcl
provider "googleworkspace" {
  impersonate_service_account = "workspace-audit@my-project.iam.gserviceaccount.com"
  subject                     = "admin@example.com"
  read_only                   = true
}

data "googleworkspace_policies" "all" {}

output "policies" {
  value = { for p in data.googleworkspace_policies.all.policies : p.id => p }
}
```

`tofu apply && tofu output -json policies > policies.json` gives a file to keep
in Git. Its order is stable, so a diff is a change somebody made.

## Resources

| Resource | Manages |
|----------|---------|
| `googleworkspace_org_unit` | An organizational unit |
| `googleworkspace_group` | A group |
| `googleworkspace_group_settings` | Who can join, post to and read a group, moderation, archiving |
| `googleworkspace_group_member` | One direct member of a group, and their role |
| `googleworkspace_role_assignment` | An administrator role given to a user, group or service account |
| `googleworkspace_policy` | A policy of the Cloud Identity Policy API: data protection rules and detectors, and the other settings Google lets it write |

| Data source | Reads |
|-------------|-------|
| `googleworkspace_org_unit` | An organizational unit, by path or ID |
| `googleworkspace_group` | A group, by address or ID |
| `googleworkspace_user` | A user, by address or ID |
| `googleworkspace_roles` | The administrator roles and their IDs |
| `googleworkspace_policies` | Settings of every service, by type |

Not covered: creating users, which belongs to an identity provider or HR system;
and, so far, Chrome policies, custom roles, domains and group aliases.

## Development

```sh
make build        # compile the provider
make test         # unit and lifecycle tests against the in-memory APIs (needs terraform on PATH)
make test-tofu    # the same lifecycle tests through OpenTofu
make generate     # regenerate docs/ from schema, examples/ and templates/
make lint         # golangci-lint
```

Acceptance tests (`make testacc`) change a real Google Workspace account. They
need `GOOGLEWORKSPACE_ACC_DOMAIN`, a domain of an account made for tests, and
credentials in the `GOOGLEWORKSPACE_*` variables. They create and delete objects
named `tf-acc-*`, and add no person to anything. `GOOGLEWORKSPACE_ACC_DLP=1` adds
the test of a detector, which needs an edition with data loss prevention.

## License

[MPL-2.0](LICENSE). See [NOTICE](NOTICE).
