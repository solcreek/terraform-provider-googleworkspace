data "googleworkspace_policies" "gmail" {
  filter = "setting.type.matches('^settings/gmail\\..*$')"
}

output "gmail" {
  value = [
    for p in data.googleworkspace_policies.gmail.policies : {
      setting  = p.setting_type
      source   = p.type
      org_unit = p.org_unit_id
      value    = jsondecode(p.value)
    }
  ]
}
