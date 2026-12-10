data "googleworkspace_org_unit" "root" {
  org_unit_path = "/"
}

resource "googleworkspace_policy" "code_names" {
  org_unit_id  = data.googleworkspace_org_unit.root.id
  setting_type = "settings/detector.word_list"

  value = jsonencode({
    displayName = "Project code names"
    description = "Names that must not leave the company"
    wordList    = { words = ["falcon", "dragon"] }
  })
}
