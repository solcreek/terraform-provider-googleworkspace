# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.1] - 2026-12-11

### Fixed

- Importing an organizational unit, a group or a policy no longer plans a change
  of `deletion_protection` from null to `true`.

## [0.1.0] - 2026-12-11

First release. Organizational units, groups, group settings, group members and
`googleworkspace_policy` (with a directory setting) passed acceptance tests
against a live Business Standard account on 2026-12-10, and
`googleworkspace_policies` read one.

Not verified live: `googleworkspace_role_assignment`, the `roles`, `user` and
`group` data sources, changing the role of a user in a group, and data
protection rules and detectors, which need another edition.

### Added

- Provider configuration: Application Default Credentials, keyless service
  account impersonation, a service account key or an access token;
  domain-wide delegation with `subject`; `quota_project`; and `read_only`, which
  asks for read-only scopes and refuses every change.
- Resources `googleworkspace_org_unit`, `googleworkspace_group`,
  `googleworkspace_group_settings`, `googleworkspace_group_member`,
  `googleworkspace_role_assignment` and `googleworkspace_policy`.
- Data sources `googleworkspace_org_unit`, `googleworkspace_group`,
  `googleworkspace_user`, `googleworkspace_roles` and
  `googleworkspace_policies`.
