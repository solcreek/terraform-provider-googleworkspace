// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	directory "google.golang.org/api/admin/directory/v1"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

type groupMemberResource struct{ clientHolder }

type groupMemberModel struct {
	ID       types.String `tfsdk:"id"`
	GroupID  types.String `tfsdk:"group_id"`
	Email    types.String `tfsdk:"email"`
	Role     types.String `tfsdk:"role"`
	MemberID types.String `tfsdk:"member_id"`
	Type     types.String `tfsdk:"type"`
}

func newGroupMemberResource() resource.Resource { return &groupMemberResource{} }

func (r *groupMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_member"
}

func (r *groupMemberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "One direct member of a group: a user, another group, or an address outside the account. " +
			"Members that are not in the configuration are left alone.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("`<group_id>/<member_id>`."),
			"group_id": schema.StringAttribute{
				MarkdownDescription: "ID of the group. Changing it replaces the membership.",
				Required:            true,
				Validators:          []validator.String{groupIDValidator()},
				PlanModifiers:       replace,
			},
			"email": schema.StringAttribute{
				MarkdownDescription: "Primary address of the member, in lowercase. Changing it replaces the membership.",
				Required:            true,
				Validators:          []validator.String{emailValidator()},
				PlanModifiers:       replace,
			},
			"role": schema.StringAttribute{
				MarkdownDescription: "`MEMBER` (the default), `MANAGER` or `OWNER`. A group can only be a `MEMBER` of another.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("MEMBER"),
				Validators:          []validator.String{stringvalidator.OneOf("MEMBER", "MANAGER", "OWNER")},
			},
			"member_id": idAttribute("ID of the member."),
			"type":      idAttribute("What the member is: `USER`, `GROUP`, `EXTERNAL` or `CUSTOMER`."),
		},
	}
}

func (m *groupMemberModel) read(v *directory.Member) {
	m.ID = types.StringValue(m.GroupID.ValueString() + "/" + v.Id)
	m.Email = types.StringValue(strings.ToLower(v.Email))
	m.Role = types.StringValue(v.Role)
	m.MemberID = types.StringValue(v.Id)
	m.Type = types.StringValue(v.Type)
}

func (r *groupMemberResource) settle(ctx context.Context, group string, want *directory.Member) error {
	return r.client.Settle(ctx, 3, func() (bool, error) {
		got, err := r.client.GetMember(ctx, group, want.Id)
		if err != nil {
			return false, err
		}
		return got.Role == want.Role, nil
	})
}

// explainRole adds what Google leaves out: it refuses a group as a manager or
// owner with "Invalid Input: memberKey" (observed 2026-12-10).
func explainRole(err error, role types.String) string {
	if workspace.IsInvalid(err) && role.ValueString() != "MEMBER" {
		return err.Error() + "\n\nIf this member is itself a group, its role can only be `MEMBER`."
	}
	return err.Error()
}

func (r *groupMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m groupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	email, group := m.Email.ValueString(), m.GroupID.ValueString()
	v, err := r.client.CreateMember(ctx, group, &directory.Member{Email: email, Role: m.Role.ValueString()})
	if workspace.IsConflict(err) {
		alreadyExists(&resp.Diagnostics, fmt.Sprintf("Membership of %s in the group %s", email, group),
			"googleworkspace_group_member.NAME", group+"/"+email)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot add the member to the group", explainRole(err, m.Role))
		return
	}
	m.read(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	if primary := m.Email.ValueString(); primary != email {
		// Keeping the alias would show a difference in every later plan.
		resp.Diagnostics.AddAttributeError(path.Root("email"), "Not a primary address",
			fmt.Sprintf("%s is an alias of %s, which was added to the group. Set `email` to the primary address.", email, primary))
		return
	}
	settled(r.settle(ctx, group, v), fmt.Sprintf("the membership of %s", email), &resp.Diagnostics)
}

func (r *groupMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m groupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	v, err := r.client.GetMember(ctx, m.GroupID.ValueString(), m.MemberID.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the group member", err.Error())
		return
	}
	m.read(v)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m groupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	group := m.GroupID.ValueString()
	v, err := r.client.UpdateMember(ctx, group, m.MemberID.ValueString(), &directory.Member{Role: m.Role.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Cannot change the role of the group member", explainRole(err, m.Role))
		return
	}
	m.Role = types.StringValue(v.Role)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	settled(r.settle(ctx, group, v), fmt.Sprintf("the membership of %s", m.Email.ValueString()), &resp.Diagnostics)
}

func (r *groupMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m groupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteMember(ctx, m.GroupID.ValueString(), m.MemberID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot remove the member from the group", err.Error())
	}
}

// ImportState accepts IDs and addresses on both sides, and stores the IDs.
func (r *groupMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	group, member, ok := strings.Cut(req.ID, "/")
	if !ok || group == "" || member == "" || strings.Contains(member, "/") {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected `<group>/<member>`, each an ID or an address, got %q.", req.ID))
		return
	}
	g, err := r.client.GetGroup(ctx, group)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot find the group %q", group), err.Error())
		return
	}
	v, err := r.client.GetMember(ctx, g.Id, member)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot find the member %q of %s", member, g.Email), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), g.Id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("member_id"), v.Id)...)
}
