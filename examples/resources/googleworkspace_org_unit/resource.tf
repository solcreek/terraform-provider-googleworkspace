resource "googleworkspace_org_unit" "engineering" {
  name        = "Engineering"
  description = "Product engineering"
}

resource "googleworkspace_org_unit" "backend" {
  name               = "Backend"
  parent_org_unit_id = googleworkspace_org_unit.engineering.id
}
