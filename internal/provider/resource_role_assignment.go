// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	directory "google.golang.org/api/admin/directory/v1"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

type roleAssignmentResource struct{ clientHolder }

type roleAssignmentModel struct {
	ID           types.String `tfsdk:"id"`
	RoleID       types.String `tfsdk:"role_id"`
	AssignedTo   types.String `tfsdk:"assigned_to"`
	OrgUnitID    types.String `tfsdk:"org_unit_id"`
	Condition    types.String `tfsdk:"condition"`
	AssigneeType types.String `tfsdk:"assignee_type"`
}

func newRoleAssignmentResource() resource.Resource { return &roleAssignmentResource{} }

func (r *roleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_role_assignment"
}

func (r *roleAssignmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An administrator role given to a user, a group or a service account. The API cannot change an " +
			"assignment, so changing any argument replaces it.\n\n" +
			"~> Do not manage the role of the user the provider acts as (`subject`): replacing or destroying that assignment " +
			"takes away the access needed to restore it.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("ID of the assignment."),
			"role_id": schema.StringAttribute{
				MarkdownDescription: "ID of the role. The `googleworkspace_roles` data source finds it by name.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(numericPattern, "must be a numeric role ID")},
				PlanModifiers:       replace,
			},
			"assigned_to": schema.StringAttribute{
				MarkdownDescription: "ID of the user or group, or the unique ID of the service account. Not an email address.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(objectIDPattern, "must be an ID, not an email address")},
				PlanModifiers:       replace,
			},
			"org_unit_id": schema.StringAttribute{
				MarkdownDescription: "ID of the organizational unit the role is limited to. Left out, the role covers the whole account. " +
					"Only some roles can be limited.",
				Optional:      true,
				Validators:    []validator.String{orgUnitIDValidator()},
				PlanModifiers: replace,
			},
			"condition": schema.StringAttribute{
				MarkdownDescription: "Condition under which the role applies. Google accepts only the exact strings listed in the " +
					"[API reference](https://developers.google.com/workspace/admin/directory/reference/rest/v1/roleAssignments), for " +
					"some roles and editions.",
				Optional:      true,
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: replace,
			},
			"assignee_type": idAttribute("What the role is assigned to, as Google reports it: `user` or `group`."),
		},
	}
}

func (m *roleAssignmentModel) read(a *directory.RoleAssignment) {
	m.ID = types.StringValue(strconv.FormatInt(a.RoleAssignmentId, 10))
	m.RoleID = types.StringValue(strconv.FormatInt(a.RoleId, 10))
	m.AssignedTo = types.StringValue(a.AssignedTo)
	m.OrgUnitID = types.StringNull()
	if a.ScopeType == "ORG_UNIT" {
		m.OrgUnitID = orgUnitIDFrom(a.OrgUnitId)
	}
	m.Condition = stringOrNull(a.Condition)
	m.AssigneeType = types.StringValue(a.AssigneeType)
}

func (r *roleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	roleID, err := strconv.ParseInt(m.RoleID.ValueString(), 10, 64)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("role_id"), "Invalid role ID", err.Error())
		return
	}
	in := &directory.RoleAssignment{
		RoleId:     roleID,
		AssignedTo: m.AssignedTo.ValueString(),
		ScopeType:  "CUSTOMER",
		Condition:  m.Condition.ValueString(),
	}
	if !m.OrgUnitID.IsNull() {
		in.ScopeType, in.OrgUnitId = "ORG_UNIT", bareOrgUnitID(m.OrgUnitID)
	}

	// Look first: what Google answers to a second identical assignment is not
	// documented, and destroying this resource must not take away a role that
	// was assigned by hand.
	existing, err := r.client.ListRoleAssignments(ctx, roleID)
	if err != nil {
		resp.Diagnostics.AddError("Cannot list the assignments of the role", err.Error())
		return
	}
	for _, a := range existing {
		if a.AssignedTo == in.AssignedTo && a.ScopeType == in.ScopeType && a.Condition == in.Condition &&
			orgUnitIDFrom(a.OrgUnitId).Equal(orgUnitIDFrom(in.OrgUnitId)) {
			alreadyExists(&resp.Diagnostics, "This role assignment", "googleworkspace_role_assignment.NAME",
				strconv.FormatInt(a.RoleAssignmentId, 10))
			return
		}
	}

	a, err := r.client.CreateRoleAssignment(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Cannot assign the role", err.Error())
		return
	}
	m.read(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	settled(r.client.Settle(ctx, 2, func() (bool, error) {
		_, err := r.client.GetRoleAssignment(ctx, m.ID.ValueString())
		return err == nil, err
	}), "the role assignment "+m.ID.ValueString(), &resp.Diagnostics)
}

func (r *roleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.client.GetRoleAssignment(ctx, m.ID.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the role assignment", err.Error())
		return
	}
	m.read(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// Update is never called: every argument replaces the assignment.
func (r *roleAssignmentResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Role assignments cannot be updated", "This is a bug in the provider.")
}

func (r *roleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m roleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteRoleAssignment(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot remove the role assignment", err.Error())
	}
}

func (r *roleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !numericPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the numeric ID of a role assignment, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
