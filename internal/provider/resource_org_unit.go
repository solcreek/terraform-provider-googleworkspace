// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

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

type orgUnitResource struct{ clientHolder }

type orgUnitModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	ParentOrgUnitID    types.String `tfsdk:"parent_org_unit_id"`
	OrgUnitPath        types.String `tfsdk:"org_unit_path"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
}

func newOrgUnitResource() resource.Resource { return &orgUnitResource{} }

func (r *orgUnitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_unit"
}

func (r *orgUnitResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An organizational unit. Google only deletes one that holds no users, devices or child units.",
		Attributes: map[string]schema.Attribute{
			"id": idAttribute("ID of the organizational unit, such as `id:03ph8a2z1234`."),
			"name": schema.StringAttribute{
				MarkdownDescription: "Name: the last part of the path.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Description. Empty by default.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(""),
			},
			"parent_org_unit_id": schema.StringAttribute{
				MarkdownDescription: "ID of the parent, such as `id:03ph8a2z1234`. Left out, a new unit is created at the root and an " +
					"existing one stays where it is. Changing it moves the unit, and the policies its users inherit change with it.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{orgUnitIDValidator()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"org_unit_path": schema.StringAttribute{
				MarkdownDescription: "Full path, such as `/Engineering/Backend`. It changes when the unit or one above it is renamed or moved.",
				Computed:            true,
			},
			"deletion_protection": deletionProtectionAttribute("policies and role assignments attached to the unit are lost with it, and a new unit gets a new ID."),
		},
	}
}

func (m *orgUnitModel) read(ou *directory.OrgUnit) {
	m.ID = types.StringValue(ou.OrgUnitId)
	m.Name = types.StringValue(ou.Name)
	m.Description = types.StringValue(ou.Description)
	m.ParentOrgUnitID = orgUnitIDFrom(ou.ParentOrgUnitId)
	m.OrgUnitPath = types.StringValue(ou.OrgUnitPath)
}

// settle waits until Google returns what was written.
func (r *orgUnitResource) settle(ctx context.Context, want *directory.OrgUnit) error {
	return r.client.Settle(ctx, 3, func() (bool, error) {
		got, err := r.client.GetOrgUnit(ctx, want.OrgUnitId)
		if err != nil {
			return false, err
		}
		return got.Name == want.Name && got.Description == want.Description && got.OrgUnitPath == want.OrgUnitPath, nil
	})
}

func (r *orgUnitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m orgUnitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := &directory.OrgUnit{Name: m.Name.ValueString(), Description: m.Description.ValueString()}
	if m.ParentOrgUnitID.IsUnknown() || m.ParentOrgUnitID.IsNull() {
		in.ParentOrgUnitPath = "/"
	} else {
		in.ParentOrgUnitId = m.ParentOrgUnitID.ValueString()
	}
	ou, err := r.client.CreateOrgUnit(ctx, in)
	if workspace.IsConflict(err) {
		alreadyExists(&resp.Diagnostics, fmt.Sprintf("Organizational unit %q", in.Name), "googleworkspace_org_unit.NAME", "id:...")
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot create the organizational unit", err.Error())
		return
	}
	m.read(ou)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	settled(r.settle(ctx, ou), "the organizational unit "+ou.OrgUnitPath, &resp.Diagnostics)
}

func (r *orgUnitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m orgUnitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ou, err := r.client.GetOrgUnit(ctx, m.ID.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the organizational unit", err.Error())
		return
	}
	m.read(ou)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *orgUnitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state orgUnitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var ou *directory.OrgUnit
	var err error
	in := &directory.OrgUnit{}
	changed := false
	if !plan.Name.Equal(state.Name) {
		in.Name, changed = plan.Name.ValueString(), true
	}
	if !plan.Description.Equal(state.Description) {
		in.Description, changed = plan.Description.ValueString(), true
		in.ForceSendFields = []string{"Description"}
	}
	if !plan.ParentOrgUnitID.Equal(state.ParentOrgUnitID) {
		in.ParentOrgUnitId, changed = plan.ParentOrgUnitID.ValueString(), true
	}
	if changed {
		ou, err = r.client.UpdateOrgUnit(ctx, state.ID.ValueString(), in)
	} else {
		ou, err = r.client.GetOrgUnit(ctx, state.ID.ValueString())
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot update the organizational unit", err.Error())
		return
	}
	plan.read(ou)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if changed {
		settled(r.settle(ctx, ou), "the organizational unit "+ou.OrgUnitPath, &resp.Diagnostics)
	}
}

func (r *orgUnitResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var m orgUnitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || deletionProtected(m.DeletionProtection, "The organizational unit "+m.OrgUnitPath.ValueString(), &resp.Diagnostics) {
		return
	}
	if err := r.client.DeleteOrgUnit(ctx, m.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot delete the organizational unit", err.Error())
	}
}

func (r *orgUnitResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !orgUnitIDPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the ID of an organizational unit, such as `id:03ph8a2z1234`, got %q. "+
				"The `googleworkspace_org_unit` data source finds the ID of a path.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	importProtected(ctx, resp)
}
