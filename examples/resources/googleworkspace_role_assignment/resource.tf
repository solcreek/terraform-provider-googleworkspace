data "googleworkspace_roles" "all" {}

data "googleworkspace_user" "helpdesk" {
  email = "helpdesk@example.com"
}

resource "googleworkspace_role_assignment" "helpdesk" {
  role_id     = one([for r in data.googleworkspace_roles.all.roles : r.id if r.name == "_HELP_DESK_ADMIN_ROLE"])
  assigned_to = data.googleworkspace_user.helpdesk.id
  org_unit_id = googleworkspace_org_unit.engineering.id
}
