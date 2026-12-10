# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

Only `googleworkspace_policies` has run against a live Google Workspace account,
with keyless impersonation and `read_only`, on 2026-12-10. No write has.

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
