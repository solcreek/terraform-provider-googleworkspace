// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

// accDomain returns the domain the acceptance tests may write to. They change
// a real account, so they need an opt-in of their own besides TF_ACC.
func accDomain(t *testing.T) string {
	t.Helper()
	domain := os.Getenv("GOOGLEWORKSPACE_ACC_DOMAIN")
	if os.Getenv("TF_ACC") != "1" || domain == "" {
		t.Skip("needs TF_ACC=1, GOOGLEWORKSPACE_ACC_DOMAIN and credentials of a Workspace account made for tests")
	}
	return domain
}

func accName(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "tf-acc-" + hex.EncodeToString(b)
}

func accTest(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	for i := range steps {
		if steps[i].Config != "" {
			steps[i].Config = header + steps[i].Config
		}
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: serve(workspace.New), Steps: steps})
}

func TestAccOrgUnitAndGroup(t *testing.T) {
	domain, name := accDomain(t), accName(t)
	config := func(suffix, join string) string {
		return fmt.Sprintf(`
resource "googleworkspace_org_unit" "test" {
  name                = "%[1]s%[3]s"
  deletion_protection = false
}
resource "googleworkspace_group" "test" {
  email               = "%[1]s%[3]s@%[2]s"
  name                = "%[1]s"
  deletion_protection = false
}
resource "googleworkspace_group_settings" "test" {
  email        = googleworkspace_group.test.email
  who_can_join = %[4]q
}
`, name, domain, suffix, join)
	}
	ignore := []string{"deletion_protection"}
	accTest(t,
		resource.TestStep{Config: config("", "INVITED_CAN_JOIN")},
		resource.TestStep{ResourceName: "googleworkspace_org_unit.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: ignore},
		resource.TestStep{ResourceName: "googleworkspace_group.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: ignore},
		resource.TestStep{Config: config("-renamed", "CAN_REQUEST_TO_JOIN")},
	)
}

// TestAccGroupMember uses a second test group as the member, so that no person
// is added to anything.
func TestAccGroupMember(t *testing.T) {
	domain, name := accDomain(t), accName(t)
	config := func(role string) string {
		return fmt.Sprintf(`
resource "googleworkspace_group" "outer" {
  email               = "%[1]s-outer@%[2]s"
  name                = "%[1]s-outer"
  deletion_protection = false
}
resource "googleworkspace_group" "inner" {
  email               = "%[1]s-inner@%[2]s"
  name                = "%[1]s-inner"
  deletion_protection = false
}
resource "googleworkspace_group_member" "test" {
  group_id = googleworkspace_group.outer.id
  email    = googleworkspace_group.inner.email
  role     = %[3]q
}
`, name, domain, role)
	}
	accTest(t,
		resource.TestStep{Config: config("MEMBER"), Check: resource.TestCheckResourceAttr("googleworkspace_group_member.test", "type", "GROUP")},
		resource.TestStep{ResourceName: "googleworkspace_group_member.test", ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: config("MANAGER"), ExpectError: regexp.MustCompile("its role can only be")},
	)
}

// TestAccPolicy sets a policy on an empty organizational unit, where it applies
// to nobody. The type is one that Google lists as writable.
func TestAccPolicy(t *testing.T) {
	accDomain(t)
	name := accName(t)
	config := func(value, extra string) string {
		return fmt.Sprintf(`
resource "googleworkspace_org_unit" "test" {
  name                = %q
  deletion_protection = false
}
resource "googleworkspace_policy" "test" {
  org_unit_id         = googleworkspace_org_unit.test.id
  setting_type        = "settings/directory.workspace_resource_type_visibility"
  deletion_protection = false
  value               = jsonencode(%s)
}
%s`, name, value, extra)
	}
	const both = `{ googleGroups = false, domainSharedContacts = false }`
	var policy string
	accTest(t,
		resource.TestStep{Config: config(both, ""), Check: resource.TestCheckResourceAttrWith("googleworkspace_policy.test", "id",
			func(v string) error { policy = v; return nil })},
		resource.TestStep{ResourceName: "googleworkspace_policy.test", ImportState: true, ImportStateVerify: true,
			ImportStateVerifyIgnore: []string{"deletion_protection"}},
		resource.TestStep{Config: config(`{ googleGroups = true }`, "")},
		resource.TestStep{
			Config: config(`{ googleGroups = true }`, `
resource "googleworkspace_policy" "second" {
  org_unit_id  = googleworkspace_org_unit.test.id
  setting_type = googleworkspace_policy.test.setting_type
  value        = jsonencode({ googleGroups = false })
}`),
			ExpectError: regexp.MustCompile("already exists"),
		},
		resource.TestStep{
			// Deleted outside Terraform: the plan creates it again.
			PreConfig: func() {
				c := accClient(t)
				if err := c.DeletePolicy(context.Background(), policy, ""); err != nil {
					t.Fatal(err)
				}
			},
			Config:           config(both, ""),
			ConfigPlanChecks: expect("googleworkspace_policy.test", plancheck.ResourceActionCreate),
		},
	)
}

// TestAccDetector creates a detector, which matches nothing by itself: only a
// rule that refers to it has an effect. It needs an edition with data loss
// prevention.
func TestAccDetector(t *testing.T) {
	accDomain(t)
	if os.Getenv("GOOGLEWORKSPACE_ACC_DLP") != "1" {
		t.Skip("needs GOOGLEWORKSPACE_ACC_DLP=1 and an edition with data loss prevention")
	}
	name := accName(t)
	config := func(words string) string {
		return fmt.Sprintf(`
resource "googleworkspace_org_unit" "test" {
  name                = %[1]q
  deletion_protection = false
}
resource "googleworkspace_policy" "test" {
  org_unit_id         = googleworkspace_org_unit.test.id
  setting_type        = "settings/detector.word_list"
  deletion_protection = false
  value = jsonencode({
    displayName = %[1]q
    description = "Made by an acceptance test"
    wordList    = { words = %[2]s }
  })
}
`, name, words)
	}
	accTest(t,
		resource.TestStep{Config: config(`["tfaccone", "tfacctwo"]`)},
		resource.TestStep{Config: config(`["tfaccone"]`)},
	)
}

// TestAccAPIFacts records what the fake assumes about reads. It writes nothing.
func TestAccAPIFacts(t *testing.T) {
	accDomain(t)
	ctx := context.Background()
	c := accClient(t)
	root, err := c.GetOrgUnit(ctx, "/")
	if err != nil {
		t.Fatalf("the root organizational unit cannot be found through a list: %v", err)
	}
	if !orgUnitIDPattern.MatchString(root.OrgUnitId) || root.ParentOrgUnitId != "" {
		t.Errorf("unexpected form of the root: id %q, parent %q", root.OrgUnitId, root.ParentOrgUnitId)
	}
	policies, err := c.ListPolicies(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range policies {
		if !policyNamePattern.MatchString(p.Name) || p.Setting == nil || !settingTypePattern.MatchString(p.Setting.Type) {
			t.Errorf("unexpected form of a policy: name %q, setting %+v", p.Name, p.Setting)
			continue
		}
		if len(p.Setting.Value) > 0 && !json.Valid(p.Setting.Value) {
			t.Errorf("%s: invalid value", p.Name)
		}
	}
}

func accClient(t *testing.T) *workspace.Client {
	t.Helper()
	c, err := workspace.New(context.Background(), workspace.Config{
		Customer: os.Getenv("GOOGLEWORKSPACE_CUSTOMER_ID"),
		Auth: workspace.AuthConfig{
			CredentialsFile:           os.Getenv("GOOGLEWORKSPACE_CREDENTIALS_FILE"),
			AccessToken:               os.Getenv("GOOGLEWORKSPACE_ACCESS_TOKEN"),
			ImpersonateServiceAccount: os.Getenv("GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT"),
			Subject:                   os.Getenv("GOOGLEWORKSPACE_SUBJECT"),
			QuotaProject:              os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
