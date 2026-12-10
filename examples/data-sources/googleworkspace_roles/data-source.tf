data "googleworkspace_roles" "all" {}

output "role_ids" {
  value = { for r in data.googleworkspace_roles.all.roles : r.name => r.id }
}
