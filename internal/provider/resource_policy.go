// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/api/cloudidentity/v1"
	"google.golang.org/api/googleapi"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

var (
	policyNamePattern  = regexp.MustCompile(`^policies/[^/\s]+$`)
	settingTypePattern = regexp.MustCompile(`^settings/[a-z0-9_]+\.[a-z0-9_.]+$`)
)

type policyResource struct{ clientHolder }

type policyModel struct {
	ID                 types.String `tfsdk:"id"`
	OrgUnitID          types.String `tfsdk:"org_unit_id"`
	GroupID            types.String `tfsdk:"group_id"`
	SettingType        types.String `tfsdk:"setting_type"`
	Value              types.String `tfsdk:"value"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
}

func newPolicyResource() resource.Resource { return &policyResource{} }

func (r *policyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_policy"
}

func (r *policyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A policy of the [Cloud Identity Policy API](https://docs.cloud.google.com/identity/docs/concepts/overview-policies): " +
			"one setting applied to an organizational unit or a group.\n\n" +
			"~> Google documents writes only for data protection rules and detectors (`settings/rule.*` and `settings/detector.*`), " +
			"although its list of settings marks others as writable, and some of those do work. The provider warns about other types " +
			"and leaves the answer to Google. Rules and detectors need an edition with data loss prevention; without it Google answers " +
			"`Permission denied`.\n\n" +
			"The API allows one request per second for the whole account, so a plan takes about a second per policy.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("Resource name of the policy, `policies/...`."),
			"org_unit_id": schema.StringAttribute{
				MarkdownDescription: "ID of the organizational unit the policy applies to, such as `id:03ph8a2z1234`. Changing it replaces the policy.",
				Required:            true,
				Validators:          []validator.String{orgUnitIDValidator()},
				PlanModifiers:       replace,
			},
			"group_id": schema.StringAttribute{
				MarkdownDescription: "ID of the group the policy applies to. Changing it replaces the policy.",
				Optional:            true,
				Validators:          []validator.String{groupIDValidator()},
				PlanModifiers:       replace,
			},
			"setting_type": schema.StringAttribute{
				MarkdownDescription: "Type of the setting, such as `settings/rule.dlp` or `settings/detector.word_list`. Changing it replaces the policy.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(settingTypePattern, "must look like `settings/rule.dlp`")},
				PlanModifiers:       replace,
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "Value of the setting as a JSON object; use `jsonencode`. The fields depend on the type: see " +
					"[the supported settings](https://docs.cloud.google.com/identity/docs/concepts/supported-policy-api-settings). " +
					"Only the fields given here are compared with Google's answer, so the ones it adds are not reported as drift. " +
					"A change replaces the whole value: give every field you care about, above all after an import.",
				Required:   true,
				Validators: []validator.String{jsonObjectValidator{}},
			},
			"deletion_protection": deletionProtectionAttribute("data that a deleted rule protected can leave the organization unnoticed."),
		},
	}
}

// repeatable reports whether a target can have several policies of a type.
func repeatable(settingType string) bool {
	return strings.HasPrefix(settingType, "settings/rule.") || strings.HasPrefix(settingType, "settings/detector.")
}

// ValidateConfig warns about types that Google does not document as writable.
func (r *policyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var t types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("setting_type"), &t)...)
	v := t.ValueString()
	if v == "" || repeatable(v) {
		return
	}
	resp.Diagnostics.AddAttributeWarning(path.Root("setting_type"), "Writing this setting is not documented",
		fmt.Sprintf("Google documents creating, changing and deleting only rules and detectors, not %s. "+
			"Try it on a test organizational unit first.", v))
}

func (m *policyModel) policy() *cloudidentity.Policy {
	p := &cloudidentity.Policy{
		PolicyQuery: &cloudidentity.PolicyQuery{OrgUnit: "orgUnits/" + bareOrgUnitID(m.OrgUnitID)},
		Setting: &cloudidentity.Setting{
			Type:  m.SettingType.ValueString(),
			Value: googleapi.RawMessage(m.Value.ValueString()),
		},
	}
	if !m.GroupID.IsNull() {
		p.PolicyQuery.Group = "groups/" + m.GroupID.ValueString()
	}
	return p
}

// managedValue returns the value to keep in the state. With nothing managed
// yet, after an import, that is everything Google returns.
func managedValue(managed types.String, remote googleapi.RawMessage) (types.String, error) {
	got, err := decodeObject(string(remote))
	if err != nil {
		return managed, fmt.Errorf("the API returned a value that is not a JSON object: %w", err)
	}
	if managed.IsNull() {
		return types.StringValue(encode(got)), nil
	}
	want, err := decodeObject(managed.ValueString())
	if err != nil {
		return managed, err
	}
	seen := encode(project(want, got))
	if seen == encode(want) {
		return managed, nil // keeps the formatting of the configuration
	}
	return types.StringValue(seen), nil
}

// settle waits until Google returns the value that was written.
func (r *policyResource) settle(ctx context.Context, m *policyModel) error {
	return r.client.Settle(ctx, 1, func() (bool, error) {
		p, err := r.client.GetPolicy(ctx, m.ID.ValueString(), m.SettingType.ValueString())
		if err != nil || p.Setting == nil {
			return false, err
		}
		seen, err := managedValue(m.Value, p.Setting.Value)
		return err == nil && seen.Equal(m.Value), err
	})
}

func (r *policyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m policyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !repeatable(m.SettingType.ValueString()) {
		// Google would overwrite the existing policy without a word.
		existing, err := r.client.FindPolicy(ctx, m.policy())
		if err != nil {
			resp.Diagnostics.AddError("Cannot check for an existing policy", err.Error())
			return
		}
		if existing != nil {
			alreadyExists(&resp.Diagnostics, fmt.Sprintf("A policy for %s on this target", m.SettingType.ValueString()),
				"googleworkspace_policy.NAME", existing.Name)
			return
		}
	}
	name, err := r.client.CreatePolicy(ctx, m.policy())
	if err != nil {
		resp.Diagnostics.AddError("Cannot create the policy", err.Error())
		return
	}
	m.ID = types.StringValue(name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	settled(r.settle(ctx, &m), name, &resp.Diagnostics)
}

func (r *policyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m policyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.GetPolicy(ctx, m.ID.ValueString(), m.SettingType.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the policy", err.Error())
		return
	}
	if p.Type == "SYSTEM" {
		resp.Diagnostics.AddError("Not an administrator's policy",
			fmt.Sprintf("%s is a default that Google sets. Create a policy to override it instead.", p.Name))
		return
	}
	if p.Setting == nil || p.PolicyQuery == nil {
		resp.Diagnostics.AddError("Cannot read the policy", "Google returned it without its setting or its target.")
		return
	}
	if m.Value, err = managedValue(m.Value, p.Setting.Value); err != nil {
		resp.Diagnostics.AddError("Cannot read the policy", err.Error())
		return
	}
	m.SettingType = types.StringValue(p.Setting.Type)
	// The two targets are immutable, and Google leaves one out when the query
	// does not narrow it to a single value.
	if ou := orgUnitIDFrom(p.PolicyQuery.OrgUnit); !ou.IsNull() {
		m.OrgUnitID = ou
	}
	if g := stringOrNull(strings.TrimPrefix(p.PolicyQuery.Group, "groups/")); !g.IsNull() {
		m.GroupID = g
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *policyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state policyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Value.Equal(state.Value) {
		if err := r.client.UpdatePolicy(ctx, plan.ID.ValueString(), plan.policy()); err != nil {
			resp.Diagnostics.AddError("Cannot update the policy", err.Error())
			return
		}
		settled(r.settle(ctx, &plan), plan.ID.ValueString(), &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *policyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m policyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || deletionProtected(m.DeletionProtection, "The policy "+m.ID.ValueString(), &resp.Diagnostics) {
		return
	}
	if err := r.client.DeletePolicy(ctx, m.ID.ValueString(), m.SettingType.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot delete the policy", err.Error())
	}
}

func (r *policyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !policyNamePattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected `policies/...`, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	importProtected(ctx, resp)
}
