// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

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

// TestAccPolicy creates a detector, which matches nothing by itself: only a
// rule that refers to it has an effect.
func TestAccPolicy(t *testing.T) {
	accDomain(t)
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
	c, err := workspace.New(ctx, workspace.Config{ReadOnly: os.Getenv("GOOGLEWORKSPACE_ACC_READ_ONLY") == "1", Auth: workspace.AuthConfig{
		CredentialsFile:           os.Getenv("GOOGLEWORKSPACE_CREDENTIALS_FILE"),
		AccessToken:               os.Getenv("GOOGLEWORKSPACE_ACCESS_TOKEN"),
		ImpersonateServiceAccount: os.Getenv("GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT"),
		Subject:                   os.Getenv("GOOGLEWORKSPACE_SUBJECT"),
		QuotaProject:              os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT"),
	}})
	if err != nil {
		t.Fatal(err)
	}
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
