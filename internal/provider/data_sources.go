// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func computed(description string) schema.StringAttribute {
	return schema.StringAttribute{MarkdownDescription: description, Computed: true}
}

// lookup is an argument that can stand in for another: exactly one is set.
func lookup(description, other string, extra ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: description + " Set either this or `" + other + "`.",
		Optional:            true,
		Computed:            true,
		Validators:          append(extra, stringvalidator.ExactlyOneOf(path.MatchRoot(other))),
	}
}

type orgUnitDataSource struct{ dataSourceBase }

type orgUnitDataModel struct {
	ID              types.String `tfsdk:"id"`
	OrgUnitPath     types.String `tfsdk:"org_unit_path"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	ParentOrgUnitID types.String `tfsdk:"parent_org_unit_id"`
}

func newOrgUnitDataSource() datasource.DataSource { return &orgUnitDataSource{} }

func (d *orgUnitDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_unit"
}

func (d *orgUnitDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An organizational unit, found by its path or its ID.",
		Attributes: map[string]schema.Attribute{
			"id":                 lookup("ID, such as `id:03ph8a2z1234`.", "org_unit_path", orgUnitIDValidator()),
			"org_unit_path":      lookup("Full path, such as `/Engineering`, or `/` for the root.", "id", stringvalidator.RegexMatches(orgUnitPathPattern, "must start with `/`")),
			"name":               computed("Name."),
			"description":        computed("Description."),
			"parent_org_unit_id": computed("ID of the parent; null for the root."),
		},
	}
}

func (d *orgUnitDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m orgUnitDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key := m.ID.ValueString() + m.OrgUnitPath.ValueString() // one of them is null
	ou, err := d.client.GetOrgUnit(ctx, key)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the organizational unit "+key, err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &orgUnitDataModel{
		ID:              types.StringValue(ou.OrgUnitId),
		OrgUnitPath:     types.StringValue(ou.OrgUnitPath),
		Name:            types.StringValue(ou.Name),
		Description:     types.StringValue(ou.Description),
		ParentOrgUnitID: orgUnitIDFrom(ou.ParentOrgUnitId),
	})...)
}

type groupDataSource struct{ dataSourceBase }

type groupDataModel struct {
	ID          types.String `tfsdk:"id"`
	Email       types.String `tfsdk:"email"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
}

func newGroupDataSource() datasource.DataSource { return &groupDataSource{} }

func (d *groupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (d *groupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A group, found by its address or its ID.",
		Attributes: map[string]schema.Attribute{
			"id":          lookup("ID of the group.", "email", groupIDValidator()),
			"email":       lookup("Address of the group, in lowercase.", "id", emailValidator()),
			"name":        computed("Display name."),
			"description": computed("Description."),
		},
	}
}

func (d *groupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m groupDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key := m.ID.ValueString() + m.Email.ValueString() // one of them is null
	g, err := d.client.GetGroup(ctx, key)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the group "+key, err.Error())
		return
	}
	if m.Email.IsNull() {
		m.Email = types.StringValue(g.Email) // otherwise keep it: it may be an alias
	}
	m.ID = types.StringValue(g.Id)
	m.Name = types.StringValue(g.Name)
	m.Description = types.StringValue(g.Description)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type userDataSource struct{ dataSourceBase }

type userDataModel struct {
	ID               types.String `tfsdk:"id"`
	Email            types.String `tfsdk:"email"`
	FullName         types.String `tfsdk:"full_name"`
	OrgUnitPath      types.String `tfsdk:"org_unit_path"`
	Suspended        types.Bool   `tfsdk:"suspended"`
	IsSuperAdmin     types.Bool   `tfsdk:"is_super_admin"`
	IsDelegatedAdmin types.Bool   `tfsdk:"is_delegated_admin"`
}

func newUserDataSource() datasource.DataSource { return &userDataSource{} }

func (d *userDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (d *userDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A user, found by address or ID. The provider only reads users: it neither creates nor changes them.",
		Attributes: map[string]schema.Attribute{
			"id":                 lookup("ID of the user.", "email"),
			"email":              lookup("Address of the user, in lowercase.", "id", emailValidator()),
			"full_name":          computed("Full name."),
			"org_unit_path":      computed("Path of the organizational unit the user is in."),
			"suspended":          schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the user is suspended."},
			"is_super_admin":     schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the user is a super administrator."},
			"is_delegated_admin": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the user holds another administrator role."},
		},
	}
}

func (d *userDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m userDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	key := m.ID.ValueString() + m.Email.ValueString() // one of them is null
	u, err := d.client.GetUser(ctx, key)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the user "+key, err.Error())
		return
	}
	if m.Email.IsNull() {
		m.Email = types.StringValue(u.PrimaryEmail) // otherwise keep it: it may be an alias
	}
	m.ID = types.StringValue(u.Id)
	m.FullName = types.StringNull()
	if u.Name != nil {
		m.FullName = types.StringValue(u.Name.FullName)
	}
	m.OrgUnitPath = types.StringValue(u.OrgUnitPath)
	m.Suspended = types.BoolValue(u.Suspended)
	m.IsSuperAdmin = types.BoolValue(u.IsAdmin)
	m.IsDelegatedAdmin = types.BoolValue(u.IsDelegatedAdmin)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type rolesDataSource struct{ dataSourceBase }

type rolesDataModel struct {
	Roles []roleDataModel `tfsdk:"roles"`
}

type roleDataModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	IsSystemRole     types.Bool   `tfsdk:"is_system_role"`
	IsSuperAdminRole types.Bool   `tfsdk:"is_super_admin_role"`
}

func newRolesDataSource() datasource.DataSource { return &rolesDataSource{} }

func (d *rolesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_roles"
}

func (d *rolesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The administrator roles of the account, both Google's and custom ones.",
		Attributes: map[string]schema.Attribute{
			"roles": schema.ListNestedAttribute{
				MarkdownDescription: "Roles, sorted by name.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":                  computed("ID, for `googleworkspace_role_assignment`."),
					"name":                computed("Name, such as `_GROUPS_ADMIN_ROLE`. The names of Google's roles start with an underscore."),
					"description":         computed("Description."),
					"is_system_role":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the role is one of Google's."},
					"is_super_admin_role": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the role is super administrator."},
				}},
			},
		},
	}
}

func (d *rolesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	roles, err := d.client.ListRoles(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot list the roles", err.Error())
		return
	}
	sort.SliceStable(roles, func(i, j int) bool { return roles[i].RoleName < roles[j].RoleName })
	m := rolesDataModel{Roles: []roleDataModel{}}
	for _, r := range roles {
		m.Roles = append(m.Roles, roleDataModel{
			ID:               types.StringValue(strconv.FormatInt(r.RoleId, 10)),
			Name:             types.StringValue(r.RoleName),
			Description:      types.StringValue(r.RoleDescription),
			IsSystemRole:     types.BoolValue(r.IsSystemRole),
			IsSuperAdminRole: types.BoolValue(r.IsSuperAdminRole),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

type policiesDataSource struct{ dataSourceBase }

type policiesDataModel struct {
	Filter   types.String      `tfsdk:"filter"`
	Policies []policyDataModel `tfsdk:"policies"`
}

type policyDataModel struct {
	ID          types.String  `tfsdk:"id"`
	Type        types.String  `tfsdk:"type"`
	SettingType types.String  `tfsdk:"setting_type"`
	OrgUnitID   types.String  `tfsdk:"org_unit_id"`
	GroupID     types.String  `tfsdk:"group_id"`
	Query       types.String  `tfsdk:"query"`
	SortOrder   types.Float64 `tfsdk:"sort_order"`
	Value       types.String  `tfsdk:"value"`
}

func newPoliciesDataSource() datasource.DataSource { return &policiesDataSource{} }

func (d *policiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_policies"
}

func (d *policiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Settings of Google Workspace, as policies of the Cloud Identity Policy API. It covers many settings " +
			"that no API can change, which makes it fit for exporting the configuration and detecting drift. " +
			"The acting user has to be a super administrator.",
		Attributes: map[string]schema.Attribute{
			"filter": schema.StringAttribute{
				MarkdownDescription: "CEL expression on the setting type, such as `setting.type.matches('^settings/gmail\\\\..*$')`. " +
					"Left out, every policy is returned.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"policies": schema.ListNestedAttribute{
				MarkdownDescription: "Policies, sorted by setting type, then by sort order.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":           computed("Resource name, `policies/...`."),
					"type":         computed("`ADMIN` for a policy an administrator set, `SYSTEM` for a default of Google's."),
					"setting_type": computed("Type of the setting, such as `settings/gmail.auto_forwarding`."),
					"org_unit_id":  computed("ID of the organizational unit it applies to."),
					"group_id":     computed("ID of the group it applies to, if any."),
					"query":        computed("CEL expression that selects whom it applies to."),
					"sort_order":   schema.Float64Attribute{Computed: true, MarkdownDescription: "Order among the policies with the same setting type."},
					"value":        computed("Value of the setting, as JSON with sorted keys."),
				}},
			},
		},
	}
}

func (d *policiesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m policiesDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := d.client.ListPolicies(ctx, m.Filter.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Cannot list the policies", err.Error())
		return
	}
	m.Policies = []policyDataModel{}
	for _, p := range list {
		out := policyDataModel{ID: types.StringValue(p.Name), Type: types.StringValue(p.Type)}
		if p.Setting != nil {
			out.SettingType = types.StringValue(p.Setting.Type)
			if len(p.Setting.Value) > 0 {
				if out.Value, err = managedValue(types.StringNull(), p.Setting.Value); err != nil {
					resp.Diagnostics.AddError("Cannot read the policy "+p.Name, err.Error())
					return
				}
			}
		}
		if q := p.PolicyQuery; q != nil {
			out.OrgUnitID = orgUnitIDFrom(q.OrgUnit)
			out.GroupID = stringOrNull(strings.TrimPrefix(q.Group, "groups/"))
			out.Query = stringOrNull(q.Query)
			out.SortOrder = types.Float64Value(q.SortOrder)
		}
		m.Policies = append(m.Policies, out)
	}
	sort.SliceStable(m.Policies, func(i, j int) bool {
		a, b := m.Policies[i], m.Policies[j]
		if a.SettingType != b.SettingType {
			return a.SettingType.ValueString() < b.SettingType.ValueString()
		}
		if a.SortOrder != b.SortOrder {
			return a.SortOrder.ValueFloat64() < b.SortOrder.ValueFloat64()
		}
		return a.ID.ValueString() < b.ID.ValueString()
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
