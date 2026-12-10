// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	directory "google.golang.org/api/admin/directory/v1"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

type groupResource struct{ clientHolder }

type groupModel struct {
	ID                 types.String `tfsdk:"id"`
	Email              types.String `tfsdk:"email"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
}

func newGroupResource() resource.Resource { return &groupResource{} }

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A group. Who may join it, post to it and see it is set with `googleworkspace_group_settings`.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("ID of the group. It stays the same when the address changes."),
			"email": schema.StringAttribute{
				MarkdownDescription: "Address of the group, in lowercase, in a domain of the account. It can be changed in place.",
				Required:            true,
				Validators:          []validator.String{emailValidator()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Description. Empty by default.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(""),
				Validators:          []validator.String{stringvalidator.LengthAtMost(4096)},
			},
			"deletion_protection": deletionProtectionAttribute("a deleted group loses its members, its archive and all access granted to it."),
		},
	}
}

func (m *groupModel) read(g *directory.Group) {
	m.ID = types.StringValue(g.Id)
	m.Email = types.StringValue(g.Email)
	m.Name = types.StringValue(g.Name)
	m.Description = types.StringValue(g.Description)
}

func (r *groupResource) settle(ctx context.Context, want *directory.Group) error {
	return r.client.Settle(ctx, 3, func() (bool, error) {
		got, err := r.client.GetGroup(ctx, want.Id)
		if err != nil {
			return false, err
		}
		return got.Email == want.Email && got.Name == want.Name && got.Description == want.Description, nil
	})
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := r.client.CreateGroup(ctx, &directory.Group{
		Email:       m.Email.ValueString(),
		Name:        m.Name.ValueString(),
		Description: m.Description.ValueString(),
	})
	if workspace.IsConflict(err) {
		alreadyExists(&resp.Diagnostics, "Address "+m.Email.ValueString(), "googleworkspace_group.NAME", m.Email.ValueString())
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot create the group", err.Error())
		return
	}
	m.read(g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	settled(r.settle(ctx, g), "the group "+g.Email, &resp.Diagnostics)
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := r.client.GetGroup(ctx, m.ID.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the group", err.Error())
		return
	}
	m.read(g)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := &directory.Group{}
	changed := false
	if !plan.Email.Equal(state.Email) {
		in.Email, changed = plan.Email.ValueString(), true
	}
	if !plan.Name.Equal(state.Name) {
		in.Name, changed = plan.Name.ValueString(), true
	}
	if !plan.Description.Equal(state.Description) {
		in.Description, changed = plan.Description.ValueString(), true
		in.ForceSendFields = []string{"Description"}
	}
	if changed {
		g, err := r.client.UpdateGroup(ctx, state.ID.ValueString(), in)
		if err != nil {
			resp.Diagnostics.AddError("Cannot update the group", err.Error())
			return
		}
		plan.read(g)
		settled(r.settle(ctx, g), "the group "+g.Email, &resp.Diagnostics)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || deletionProtected(m.DeletionProtection, "The group "+m.Email.ValueString(), &resp.Diagnostics) {
		return
	}
	if err := r.client.DeleteGroup(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot delete the group", err.Error())
	}
}

// ImportState accepts an address as well as an ID, and stores the ID.
func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	g, err := r.client.GetGroup(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError(fmt.Sprintf("Cannot find the group %q", req.ID), err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), g.Id)...)
	importProtected(ctx, resp)
}
