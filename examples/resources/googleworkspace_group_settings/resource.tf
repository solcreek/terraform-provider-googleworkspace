resource "googleworkspace_group_settings" "engineering" {
  email = googleworkspace_group.engineering.email

  who_can_join            = "INVITED_CAN_JOIN"
  who_can_post_message    = "ALL_IN_DOMAIN_CAN_POST"
  who_can_view_group      = "ALL_MEMBERS_CAN_VIEW"
  who_can_view_membership = "ALL_IN_DOMAIN_CAN_VIEW"
  allow_external_members  = false
}
