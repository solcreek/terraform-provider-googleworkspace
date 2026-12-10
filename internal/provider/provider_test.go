// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	framework "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

// TestMain serves the in-process provider under the solcreek namespace, which
// the test configurations name in required_providers, so the same tests run
// under Terraform and OpenTofu (TF_ACC_TERRAFORM_PATH=$(command -v tofu)).
func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC_PROVIDER_NAMESPACE") == "" {
		_ = os.Setenv("TF_ACC_PROVIDER_NAMESPACE", "solcreek")
	}
	if os.Getenv("TF_ACC_PROVIDER_HOST") == "" && filepath.Base(os.Getenv("TF_ACC_TERRAFORM_PATH")) == "tofu" {
		_ = os.Setenv("TF_ACC_PROVIDER_HOST", "registry.opentofu.org")
	}
	// Credentials of the person running the tests must not reach them.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GOOGLEWORKSPACE_") && os.Getenv("TF_ACC") == "" {
			_ = os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}

const header = `
terraform {
  required_providers {
    googleworkspace = {
      source = "solcreek/googleworkspace"
    }
  }
}
`

type factories = map[string]func() (tfprotov6.ProviderServer, error)

// factories serves the provider against the fake. Only tests can point it at
// another endpoint: the provider configuration has no argument for it.
func (f *fakeGoogle) factories() factories {
	return serve(func(ctx context.Context, cfg workspace.Config) (*workspace.Client, error) {
		return workspace.NewForTesting(ctx, cfg, f.URL)
	})
}

func serve(newClient func(context.Context, workspace.Config) (*workspace.Client, error)) factories {
	var p framework.Provider = &googleWorkspaceProvider{version: "test", newClient: newClient}
	return factories{"googleworkspace": providerserver.NewProtocol6WithError(p)}
}

// run applies steps against the fake, and checks that they leave nothing but
// the resource types named in keeps.
func (f *fakeGoogle) run(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	for i := range steps {
		if steps[i].Config != "" {
			steps[i].Config = header + steps[i].Config
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: f.factories(),
		Steps:                    steps,
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.orgUnits) != 1 || len(f.groups) != 0 || len(f.assignments) != 0 || len(f.policies) != 1 {
				t.Errorf("objects left behind: %v %v %v %v", f.orgUnits, f.groups, f.assignments, f.policies)
			}
			return nil
		},
	})
}

func TestProviderConfiguration(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing.json"))
	notAKey := filepath.Join(t.TempDir(), "user.json")
	if err := os.WriteFile(notAKey, []byte(`{"type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ config, want string }{
		"no credentials":        {``, `no Application Default Credentials found`},
		"token and subject":     {`access_token = "x"` + "\n" + `subject = "a@example.com"`, `access_token cannot be\s+combined`},
		"subject without agent": {`subject = "a@example.com"`, `subject requires\s+credentials_file`},
		"key and impersonation": {`credentials_file = "x"` + "\n" + `impersonate_service_account = "sa@p.iam.gserviceaccount.com"`, `cannot be\s+combined`},
		"not a key":             {`credentials_file = "` + notAKey + `"`, `must contain a service\s+account key`},
		"customer":              {`customer_id = "example.com"`, `must be a customer ID`},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: serve(workspace.New),
				Steps: []resource.TestStep{{
					Config:      header + "provider \"googleworkspace\" {\n" + tc.config + "\n}\ndata \"googleworkspace_roles\" \"all\" {}\n",
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

func TestReadOnlyRefusesWrites(t *testing.T) {
	f := newFakeGoogle(t)
	f.run(t,
		resource.TestStep{
			Config: `
provider "googleworkspace" {
  read_only = true
}
data "googleworkspace_roles" "all" {}
resource "googleworkspace_group" "g" {
  email = "eng@example.com"
  name  = "Engineering"
}
`,
			ExpectError: regexp.MustCompile("read_only = true"),
		})
	if len(f.writes) != 0 {
		t.Errorf("a read-only provider wrote: %v", f.writes)
	}
}
