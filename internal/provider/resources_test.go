// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func expect(name string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, action)}}
}

func attrOf(address, attribute string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs := s.RootModule().Resources[address]
		if rs == nil {
			return "", errors.New(address + " is not in the state")
		}
		return rs.Primary.Attributes[attribute], nil
	}
}

func TestOrgUnit(t *testing.T) {
	f := newFakeGoogle(t)
	f.lag = 3
	const child = "googleworkspace_org_unit.child"
	config := func(parentName, childArgs string) string {
		return fmt.Sprintf(`
resource "googleworkspace_org_unit" "parent" {
  name                = %q
  deletion_protection = false
}
resource "googleworkspace_org_unit" "child" {
  name = "Backend"
  %s
}
`, parentName, childArgs)
	}
	const parentRef = "parent_org_unit_id = googleworkspace_org_unit.parent.id\n"
	f.run(t,
		resource.TestStep{
			Config: config("Engineering", parentRef+`description = "Servers"`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("googleworkspace_org_unit.parent", "parent_org_unit_id", fakeRootOU),
				resource.TestCheckResourceAttr(child, "org_unit_path", "/Engineering/Backend"),
				resource.TestCheckResourceAttr(child, "description", "Servers"),
				resource.TestCheckResourceAttr(child, "deletion_protection", "true"),
			),
		},
		resource.TestStep{
			// Clearing the description has to reach Google.
			Config:           config("Engineering", parentRef),
			ConfigPlanChecks: expect(child, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(child, "description", ""),
		},
		resource.TestStep{
			ResourceName: child, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"deletion_protection"},
		},
		resource.TestStep{
			ResourceName: child, ImportState: true, ImportStateId: "/Engineering/Backend",
			ExpectError: regexp.MustCompile("Invalid import ID"),
		},
		resource.TestStep{
			Config:      config("Engineering", parentRef),
			Destroy:     true,
			ExpectError: regexp.MustCompile("Deletion protection is enabled"),
		},
		resource.TestStep{
			Config: config("Engineering", "parent_org_unit_id = \""+fakeRootOU+"\"\ndeletion_protection = false"),
			Check:  resource.TestCheckResourceAttr(child, "org_unit_path", "/Backend"),
		},
		resource.TestStep{
			// Deleted by hand: created again.
			PreConfig: func() {
				f.mutate(func() {
					for id, ou := range f.orgUnits {
						if ou["name"] == "Backend" {
							delete(f.orgUnits, id)
						}
					}
				})
			},
			Config:           config("Engineering", "deletion_protection = false"),
			ConfigPlanChecks: expect(child, plancheck.ResourceActionCreate),
		},
	)
}

func TestGroupWithSettingsAndMember(t *testing.T) {
	f := newFakeGoogle(t)
	f.lag = 2
	const (
		group    = "googleworkspace_group.eng"
		settings = "googleworkspace_group_settings.eng"
		member   = "googleworkspace_group_member.ada"
	)
	config := func(email, settings, role string) string {
		return fmt.Sprintf(`
resource "googleworkspace_group" "eng" {
  email               = %q
  name                = "Engineering"
  deletion_protection = false
}
resource "googleworkspace_group_settings" "eng" {
  email = googleworkspace_group.eng.email
  %s
}
resource "googleworkspace_group_member" "ada" {
  group_id = googleworkspace_group.eng.id
  email    = "ada@example.com"
  role     = %q
}
`, email, settings, role)
	}
	f.run(t,
		resource.TestStep{
			Config: config("eng@example.com", `who_can_join = "INVITED_CAN_JOIN"`, "MEMBER"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(group, "description", ""),
				resource.TestCheckResourceAttr(settings, "who_can_join", "INVITED_CAN_JOIN"),
				resource.TestCheckResourceAttr(settings, "who_can_post_message", "ANYONE_CAN_POST"),
				resource.TestCheckResourceAttr(settings, "allow_external_members", "false"),
				resource.TestCheckResourceAttr(member, "type", "USER"),
			),
		},
		resource.TestStep{
			// archive_only changes a setting that is not configured.
			Config:           config("eng@example.com", "who_can_join = \"INVITED_CAN_JOIN\"\narchive_only = true", "OWNER"),
			ConfigPlanChecks: expect(member, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(settings, "who_can_post_message", "NONE_CAN_POST"),
				resource.TestCheckResourceAttr(member, "role", "OWNER"),
			),
		},
		resource.TestStep{
			Config:      config("eng@example.com", "archive_only = true\nwho_can_post_message = \"ANYONE_CAN_POST\"", "OWNER"),
			ExpectError: regexp.MustCompile(`Google did not apply every setting`),
		},
		resource.TestStep{
			Config: config("eng@example.com", "custom_footer_text = \"Hello\"\narchive_only = false", "OWNER"),
		},
		resource.TestStep{
			Config: config("eng@example.com", "custom_footer_text = \"\"", "OWNER"),
			Check:  resource.TestCheckResourceAttr(settings, "custom_footer_text", ""),
		},
		resource.TestStep{ResourceName: group, ImportState: true, ImportStateIdFunc: attrOf(group, "email"),
			ImportStateVerify: true, ImportStateVerifyIgnore: []string{"deletion_protection"}},
		resource.TestStep{ResourceName: settings, ImportState: true, ImportStateIdFunc: attrOf(settings, "email"), ImportStateVerify: true},
		resource.TestStep{ResourceName: member, ImportState: true, ImportStateId: "eng@example.com/ada@example.com", ImportStateVerify: true},
		resource.TestStep{
			// A new address keeps the group and its members.
			Config:           config("engineering@example.com", "", "OWNER"),
			ConfigPlanChecks: expect(group, plancheck.ResourceActionUpdate),
			Check:            resource.TestCheckResourceAttr(settings, "email", "engineering@example.com"),
		},
	)
}

func TestNothingIsTakenOver(t *testing.T) {
	f := newFakeGoogle(t)
	f.groups["03manual"] = object{"id": "03manual", "email": "manual@example.com", "name": "Manual"}
	f.members["03manual"] = map[string]object{"9": {"id": "9", "email": "ada@example.com", "role": "MEMBER", "type": "USER"}}
	f.assignments["5"] = object{"roleAssignmentId": "5", "roleId": "1", "assignedTo": "42", "scopeType": "CUSTOMER"}
	for _, tc := range []struct{ config, want string }{
		{`resource "googleworkspace_group" "g" {
  email = "manual@example.com"
  name  = "Manual"
}`, `tofu import googleworkspace_group.NAME\s+manual@example.com`},
		{`resource "googleworkspace_group_member" "m" {
  group_id = "03manual"
  email    = "ada@example.com"
}`, `tofu import googleworkspace_group_member.NAME\s+03manual/ada@example.com`},
		{`resource "googleworkspace_role_assignment" "r" {
  role_id     = "1"
  assigned_to = "42"
}`, `tofu import googleworkspace_role_assignment.NAME 5`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: f.factories(),
			Steps:                    []resource.TestStep{{Config: header + tc.config, ExpectError: regexp.MustCompile(tc.want)}},
		})
	}
	if len(f.groups) != 1 || len(f.members["03manual"]) != 1 || len(f.assignments) != 1 {
		t.Error("an existing object was deleted")
	}
}

func TestMemberAlias(t *testing.T) {
	f := newFakeGoogle(t)
	f.run(t, resource.TestStep{
		Config: `
resource "googleworkspace_group" "g" {
  email               = "eng@example.com"
  name                = "Engineering"
  deletion_protection = false
}
resource "googleworkspace_group_member" "m" {
  group_id = googleworkspace_group.g.id
  email    = "alias@example.com"
}`,
		ExpectError: regexp.MustCompile(`alias@example.com is an alias of ada@example.com`),
	})
}

func TestRoleAssignment(t *testing.T) {
	f := newFakeGoogle(t)
	const name = "googleworkspace_role_assignment.groups"
	config := func(scope string) string {
		return `
data "googleworkspace_roles" "all" {}
data "googleworkspace_user" "ada" {
  email = "ada@example.com"
}
resource "googleworkspace_role_assignment" "groups" {
  role_id     = one([for r in data.googleworkspace_roles.all.roles : r.id if r.name == "_GROUPS_ADMIN_ROLE"])
  assigned_to = data.googleworkspace_user.ada.id
  ` + scope + `
}`
	}
	f.run(t,
		resource.TestStep{
			Config: config(""),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(name, "role_id", "1"),
				resource.TestCheckNoResourceAttr(name, "org_unit_id"),
				resource.TestCheckResourceAttr("data.googleworkspace_roles.all", "roles.#", "2"),
			),
		},
		resource.TestStep{
			Config:           config(`org_unit_id = "id:03abc"`),
			ConfigPlanChecks: expect(name, plancheck.ResourceActionDestroyBeforeCreate),
			Check:            resource.TestCheckResourceAttr(name, "org_unit_id", "id:03abc"),
		},
		resource.TestStep{ResourceName: name, ImportState: true, ImportStateVerify: true},
	)
}

func policyConfig(value string) string {
	return `
data "googleworkspace_org_unit" "root" {
  org_unit_path = "/"
}
resource "googleworkspace_policy" "words" {
  org_unit_id         = data.googleworkspace_org_unit.root.id
  setting_type        = "settings/detector.word_list"
  deletion_protection = false
  value = jsonencode(` + value + `)
}`
}

func TestPolicy(t *testing.T) {
	f := newFakeGoogle(t)
	const name = "googleworkspace_policy.words"
	first := policyConfig(`{ displayName = "Code names", wordList = { words = ["falcon", "dragon"] } }`)
	f.run(t,
		resource.TestStep{
			// The plan after this step is empty although Google adds createTime.
			Config: first,
			Check: resource.TestCheckResourceAttr(name, "value",
				`{"displayName":"Code names","wordList":{"words":["falcon","dragon"]}}`),
		},
		resource.TestStep{
			Config: policyConfig(`{ displayName = "Code names", description = "", wordList = { words = ["falcon"] } }`),
			Check: func(*terraform.State) error {
				f.mu.Lock()
				defer f.mu.Unlock()
				for _, p := range f.policies {
					if p["type"] == "ADMIN" && !strings.Contains(encode(p), `"words":["falcon"]`) {
						return fmt.Errorf("not updated: %v", p)
					}
				}
				return nil
			},
		},
		resource.TestStep{
			// A change made in the Admin console shows up and is undone.
			PreConfig: func() {
				f.mutate(func() {
					for _, p := range f.policies {
						if p["type"] == "ADMIN" {
							p["setting"].(object)["value"].(object)["displayName"] = "Changed by hand"
						}
					}
				})
			},
			Config:           first,
			ConfigPlanChecks: expect(name, plancheck.ResourceActionUpdate),
		},
		resource.TestStep{
			ResourceName: name, ImportState: true, ImportStateVerify: true,
			// An import has no configuration to compare with, so it holds createTime as well.
			ImportStateVerifyIgnore: []string{"deletion_protection", "value"},
		},
		resource.TestStep{
			ResourceName: name, ImportState: true, ImportStateId: "policies/system1",
			ExpectError: regexp.MustCompile("a default that Google sets"),
		},
	)
}

func TestPolicyDeletedByHand(t *testing.T) {
	f := newFakeGoogle(t)
	config := policyConfig(`{ displayName = "Code names", wordList = { words = ["falcon"] } }`)
	remove := func() {
		f.mutate(func() {
			for n, p := range f.policies {
				if p["type"] == "ADMIN" {
					delete(f.policies, n)
				}
			}
		})
	}
	f.run(t,
		resource.TestStep{Config: config},
		resource.TestStep{PreConfig: remove, Config: config,
			ConfigPlanChecks: expect("googleworkspace_policy.words", plancheck.ResourceActionCreate)},
	)
}

func TestPolicyIsNotOverwritten(t *testing.T) {
	f := newFakeGoogle(t)
	f.policies["policies/manual"] = object{
		"name": "policies/manual", "customer": "customers/" + fakeCustomer, "type": "ADMIN", "policyQuery": object{"orgUnit": "orgUnits/00root"},
		"setting": object{"type": "settings/calendar.appointment_schedules", "value": object{"enablePayments": false}},
	}
	config := func(orgUnit string) string {
		return fmt.Sprintf(`
resource "googleworkspace_policy" "payments" {
  org_unit_id         = %q
  setting_type        = "settings/calendar.appointment_schedules"
  value               = jsonencode({ enablePayments = true })
  deletion_protection = false
}`, orgUnit)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps: []resource.TestStep{
			{Config: header + config("id:00root"), ExpectError: regexp.MustCompile(`tofu import googleworkspace_policy.NAME\s+policies/manual`)},
			{Config: header + config("id:0other")}, // another target is free
		},
	})
	if v := encode(f.policies["policies/manual"]["setting"]); !strings.Contains(v, `"enablePayments":false`) {
		t.Errorf("the existing policy was changed: %s", v)
	}
}

// Adopting objects that match the configuration must not show up as a change.
func TestImportChangesNothing(t *testing.T) {
	f := newFakeGoogle(t)
	f.orgUnits["id:0eng"] = object{"orgUnitId": "id:0eng", "orgUnitPath": "/Engineering", "name": "Engineering",
		"description": "", "parentOrgUnitId": fakeRootOU, "parentOrgUnitPath": "/"}
	f.groups["0team"] = object{"id": "0team", "email": "team@example.com", "name": "Team", "description": ""}
	f.policies["policies/manual"] = object{
		"name": "policies/manual", "customer": "customers/" + fakeCustomer, "type": "ADMIN", "policyQuery": object{"orgUnit": "orgUnits/00root"},
		"setting": object{"type": "settings/calendar.appointment_schedules", "value": object{"enablePayments": false}},
	}
	config := func(extra string) string {
		return fmt.Sprintf(`
import {
  to = googleworkspace_org_unit.x
  id = "id:0eng"
}
import {
  to = googleworkspace_group.x
  id = "team@example.com"
}
import {
  to = googleworkspace_policy.x
  id = "policies/manual"
}
resource "googleworkspace_org_unit" "x" {
  name = "Engineering"
  %[1]s
}
resource "googleworkspace_group" "x" {
  email = "team@example.com"
  name  = "Team"
  %[1]s
}
resource "googleworkspace_policy" "x" {
  org_unit_id  = "id:00root"
  setting_type = "settings/calendar.appointment_schedules"
  value        = jsonencode({ enablePayments = false })
  %[1]s
}`, extra)
	}
	f.run(t,
		resource.TestStep{Config: config(""), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction("googleworkspace_org_unit.x", plancheck.ResourceActionNoop),
			plancheck.ExpectResourceAction("googleworkspace_group.x", plancheck.ResourceActionNoop),
			plancheck.ExpectResourceAction("googleworkspace_policy.x", plancheck.ResourceActionNoop),
		}}},
		resource.TestStep{Config: config("deletion_protection = false")}, // so that the test can clean up
	)
}

func TestGroupAsMember(t *testing.T) {
	f := newFakeGoogle(t)
	config := func(role string) string {
		return fmt.Sprintf(`
resource "googleworkspace_group" "outer" {
  email               = "outer@example.com"
  name                = "outer"
  deletion_protection = false
}
resource "googleworkspace_group" "inner" {
  email               = "inner@example.com"
  name                = "inner"
  deletion_protection = false
}
resource "googleworkspace_group_member" "m" {
  group_id = googleworkspace_group.outer.id
  email    = googleworkspace_group.inner.email
  role     = %q
}`, role)
	}
	f.run(t,
		resource.TestStep{Config: config("OWNER"), ExpectError: regexp.MustCompile(`its role can only be\s+.MEMBER.`)},
		resource.TestStep{Config: config("MEMBER"), Check: resource.TestCheckResourceAttr("googleworkspace_group_member.m", "type", "GROUP")},
	)
}

// JSON that is not in jsonencode's form must not show up as a difference in
// the plan that the test framework makes after the step.
func TestPolicyKeepsFormatting(t *testing.T) {
	f := newFakeGoogle(t)
	f.run(t, resource.TestStep{Config: `
resource "googleworkspace_policy" "words" {
  org_unit_id         = "id:00root"
  setting_type        = "settings/detector.word_list"
  deletion_protection = false
  value               = <<-EOT
    { "wordList": {"words": ["falcon"]},
      "displayName": "Code names" }
  EOT
}`})
}

func TestPolicyValidation(t *testing.T) {
	f := newFakeGoogle(t)
	for value, want := range map[string]string{
		`["a"]`: `Invalid JSON object`,
		`null`:  `Invalid JSON object`,
	} {
		f.run(t, resource.TestStep{Config: policyConfig(value), ExpectError: regexp.MustCompile(want)})
	}
}

func TestPoliciesDataSource(t *testing.T) {
	f := newFakeGoogle(t)
	const name = "data.googleworkspace_policies.gmail"
	f.run(t, resource.TestStep{
		Config: `
provider "googleworkspace" {
  read_only = true
}
data "googleworkspace_policies" "gmail" {
  filter = "setting.type == 'settings/gmail.auto_forwarding'"
}
data "googleworkspace_policies" "none" {
  filter = "setting.type == 'settings/none.such'"
}`,
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(name, "policies.#", "1"),
			resource.TestCheckResourceAttr(name, "policies.0.type", "SYSTEM"),
			resource.TestCheckResourceAttr(name, "policies.0.org_unit_id", "id:00root"),
			resource.TestCheckResourceAttr(name, "policies.0.value", `{"enableAutoForwarding":true}`),
			resource.TestCheckNoResourceAttr(name, "policies.0.group_id"),
			resource.TestCheckResourceAttr("data.googleworkspace_policies.none", "policies.#", "0"),
		),
	})
}
