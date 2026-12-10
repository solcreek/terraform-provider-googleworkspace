resource "googleworkspace_group_member" "engineering" {
  for_each = {
    "ada@example.com"   = "OWNER"
    "grace@example.com" = "MEMBER"
  }

  group_id = googleworkspace_group.engineering.id
  email    = each.key
  role     = each.value
}
