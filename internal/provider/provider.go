// SPDX-License-Identifier: MPL-2.0

// Package provider implements the googleworkspace provider.
package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

var customerPattern = regexp.MustCompile(`^(my_customer|C[A-Za-z0-9]+)$`)

type googleWorkspaceProvider struct {
	version string
	// newClient is replaced by tests, which serve the APIs in-process.
	newClient func(context.Context, workspace.Config) (*workspace.Client, error)
}

type providerModel struct {
	CustomerID                types.String `tfsdk:"customer_id"`
	CredentialsFile           types.String `tfsdk:"credentials_file"`
	AccessToken               types.String `tfsdk:"access_token"`
	ImpersonateServiceAccount types.String `tfsdk:"impersonate_service_account"`
	Subject                   types.String `tfsdk:"subject"`
	QuotaProject              types.String `tfsdk:"quota_project"`
	ReadOnly                  types.Bool   `tfsdk:"read_only"`
}

// New returns the provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &googleWorkspaceProvider{version: version, newClient: workspace.New}
	}
}

func (p *googleWorkspaceProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "googleworkspace"
	resp.Version = p.version
}

func (p *googleWorkspaceProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage the configuration of a Google Workspace or Cloud Identity account.",
		Attributes: map[string]schema.Attribute{
			"customer_id": schema.StringAttribute{
				MarkdownDescription: "Customer ID, such as `C01abc234`. Defaults to `GOOGLEWORKSPACE_CUSTOMER_ID`, then to " +
					"`my_customer`: the account the acting user belongs to.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.RegexMatches(customerPattern, "must be a customer ID that starts with `C`, or `my_customer`")},
			},
			"credentials_file": schema.StringAttribute{
				MarkdownDescription: "Path to a service account key. Defaults to `GOOGLEWORKSPACE_CREDENTIALS_FILE`. " +
					"Prefer `impersonate_service_account`, which needs no key.",
				Optional: true,
			},
			"access_token": schema.StringAttribute{
				MarkdownDescription: "OAuth access token, used as it is and never refreshed. Defaults to `GOOGLEWORKSPACE_ACCESS_TOKEN`.",
				Optional:            true,
				Sensitive:           true,
			},
			"impersonate_service_account": schema.StringAttribute{
				MarkdownDescription: "Email address of a service account to impersonate, starting from Application Default Credentials. " +
					"Defaults to `GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT`.",
				Optional: true,
			},
			"subject": schema.StringAttribute{
				MarkdownDescription: "Email address of the administrator the service account acts as, through domain-wide delegation. " +
					"Defaults to `GOOGLEWORKSPACE_SUBJECT`. Requires `impersonate_service_account` or `credentials_file`.",
				Optional: true,
			},
			"quota_project": schema.StringAttribute{
				MarkdownDescription: "Google Cloud project that the requests count against. Defaults to `GOOGLE_CLOUD_QUOTA_PROJECT`. " +
					"Needed with user credentials; a service account uses its own project.",
				Optional: true,
			},
			"read_only": schema.BoolAttribute{
				MarkdownDescription: "Ask for read-only scopes and refuse every change. Meant for exporting the configuration and " +
					"detecting drift. The Groups Settings API has no read-only scope, so `googleworkspace_group_settings` still needs the full one.",
				Optional: true,
			},
		},
	}
}

func (p *googleWorkspaceProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !req.Config.Raw.IsFullyKnown() {
		resp.Diagnostics.AddError("Unknown provider configuration",
			"The provider configuration depends on a value that is not known until apply. Apply that first, or set the value directly.")
		return
	}
	env := func(v types.String, name string) string {
		if v.IsNull() {
			return os.Getenv(name)
		}
		return v.ValueString()
	}
	cfg := workspace.Config{
		Customer:  env(m.CustomerID, "GOOGLEWORKSPACE_CUSTOMER_ID"),
		ReadOnly:  m.ReadOnly.ValueBool(),
		UserAgent: "terraform-provider-googleworkspace/" + p.version,
		Auth: workspace.AuthConfig{
			CredentialsFile:           env(m.CredentialsFile, "GOOGLEWORKSPACE_CREDENTIALS_FILE"),
			AccessToken:               env(m.AccessToken, "GOOGLEWORKSPACE_ACCESS_TOKEN"),
			ImpersonateServiceAccount: env(m.ImpersonateServiceAccount, "GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT"),
			Subject:                   env(m.Subject, "GOOGLEWORKSPACE_SUBJECT"),
			QuotaProject:              env(m.QuotaProject, "GOOGLE_CLOUD_QUOTA_PROJECT"),
		},
	}
	if cfg.Customer != "" && !customerPattern.MatchString(cfg.Customer) {
		resp.Diagnostics.AddError("Invalid customer ID",
			fmt.Sprintf("Expected a customer ID that starts with `C`, or `my_customer`, got %q.", cfg.Customer))
		return
	}
	client, err := p.newClient(ctx, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Cannot authenticate to Google", err.Error())
		return
	}
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *googleWorkspaceProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newOrgUnitResource,
		newGroupResource,
		newGroupSettingsResource,
		newGroupMemberResource,
		newRoleAssignmentResource,
		newPolicyResource,
	}
}

func (p *googleWorkspaceProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newOrgUnitDataSource,
		newGroupDataSource,
		newUserDataSource,
		newRolesDataSource,
		newPoliciesDataSource,
	}
}
