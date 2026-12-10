// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/api/groupssettings/v1"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

// groupSetting describes one setting. The API spells booleans as the strings
// "true" and "false", so every field is a string on that side.
type groupSetting struct {
	name        string
	goName      string // for ForceSendFields, which an empty text needs
	field       func(*groupssettings.Groups) *string
	boolean     bool
	values      []string // allowed values; nil for free text and booleans
	description string
}

// groupSettings lists the settings of the API as of 2026-12-10, without the
// ones it documents as deprecated or merged into another.
var groupSettings = []groupSetting{
	{name: "allow_external_members", goName: "AllowExternalMembers", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.AllowExternalMembers },
		description: "Whether people outside the organization can be members."},
	{name: "allow_web_posting", goName: "AllowWebPosting", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.AllowWebPosting },
		description: "Whether members can post from the web."},
	{name: "archive_only", goName: "ArchiveOnly", boolean: true,
		field: func(g *groupssettings.Groups) *string { return &g.ArchiveOnly },
		description: "Whether the group only keeps its archive and accepts no messages. Turning it on also sets " +
			"`who_can_post_message` to `NONE_CAN_POST`."},
	{name: "custom_footer_text", goName: "CustomFooterText",
		field:       func(g *groupssettings.Groups) *string { return &g.CustomFooterText },
		description: "Text of the footer, shown when `include_custom_footer` is on."},
	{name: "custom_reply_to", goName: "CustomReplyTo",
		field:       func(g *groupssettings.Groups) *string { return &g.CustomReplyTo },
		description: "Address that replies go to when `reply_to` is `REPLY_TO_CUSTOM`."},
	{name: "default_message_deny_notification_text", goName: "DefaultMessageDenyNotificationText",
		field:       func(g *groupssettings.Groups) *string { return &g.DefaultMessageDenyNotificationText },
		description: "Text sent to the author of a rejected message when `send_message_deny_notification` is on."},
	{name: "default_sender", goName: "DefaultSender", values: []string{"DEFAULT_SELF", "GROUP"},
		field:       func(g *groupssettings.Groups) *string { return &g.DefaultSender },
		description: "Who messages are sent as by default."},
	{name: "enable_collaborative_inbox", goName: "EnableCollaborativeInbox", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.EnableCollaborativeInbox },
		description: "Whether the group is a collaborative inbox."},
	{name: "include_custom_footer", goName: "IncludeCustomFooter", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.IncludeCustomFooter },
		description: "Whether messages carry `custom_footer_text`."},
	{name: "include_in_global_address_list", goName: "IncludeInGlobalAddressList", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.IncludeInGlobalAddressList },
		description: "Whether the group is in the global address list."},
	{name: "is_archived", goName: "IsArchived", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.IsArchived },
		description: "Whether messages are archived."},
	{name: "members_can_post_as_the_group", goName: "MembersCanPostAsTheGroup", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.MembersCanPostAsTheGroup },
		description: "Whether members can post with the address of the group."},
	{name: "message_moderation_level", goName: "MessageModerationLevel",
		values:      []string{"MODERATE_ALL_MESSAGES", "MODERATE_NON_MEMBERS", "MODERATE_NEW_MEMBERS", "MODERATE_NONE"},
		field:       func(g *groupssettings.Groups) *string { return &g.MessageModerationLevel },
		description: "Which messages wait for approval."},
	{name: "primary_language", goName: "PrimaryLanguage",
		field:       func(g *groupssettings.Groups) *string { return &g.PrimaryLanguage },
		description: "Language tag, such as `en_US`."},
	{name: "reply_to", goName: "ReplyTo",
		values: []string{"REPLY_TO_CUSTOM", "REPLY_TO_SENDER", "REPLY_TO_LIST", "REPLY_TO_OWNER", "REPLY_TO_IGNORE",
			"REPLY_TO_MANAGERS"},
		field:       func(g *groupssettings.Groups) *string { return &g.ReplyTo },
		description: "Who replies go to."},
	{name: "send_message_deny_notification", goName: "SendMessageDenyNotification", boolean: true,
		field:       func(g *groupssettings.Groups) *string { return &g.SendMessageDenyNotification },
		description: "Whether the author of a rejected message is told."},
	{name: "spam_moderation_level", goName: "SpamModerationLevel",
		values:      []string{"ALLOW", "MODERATE", "SILENTLY_MODERATE", "REJECT"},
		field:       func(g *groupssettings.Groups) *string { return &g.SpamModerationLevel },
		description: "What happens to suspected spam."},
	{name: "who_can_assist_content", goName: "WhoCanAssistContent",
		values:      []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "MANAGERS_ONLY", "OWNERS_ONLY", "NONE"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanAssistContent },
		description: "Who can assign, label and resolve conversations."},
	{name: "who_can_contact_owner", goName: "WhoCanContactOwner",
		values: []string{"ALL_IN_DOMAIN_CAN_CONTACT", "ALL_MANAGERS_CAN_CONTACT", "ALL_MEMBERS_CAN_CONTACT",
			"ANYONE_CAN_CONTACT", "ALL_OWNERS_CAN_CONTACT"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanContactOwner },
		description: "Who can contact the owners."},
	{name: "who_can_discover_group", goName: "WhoCanDiscoverGroup",
		values:      []string{"ANYONE_CAN_DISCOVER", "ALL_IN_DOMAIN_CAN_DISCOVER", "ALL_MEMBERS_CAN_DISCOVER"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanDiscoverGroup },
		description: "Who finds the group in the directory and in searches."},
	{name: "who_can_join", goName: "WhoCanJoin",
		values:      []string{"ANYONE_CAN_JOIN", "ALL_IN_DOMAIN_CAN_JOIN", "INVITED_CAN_JOIN", "CAN_REQUEST_TO_JOIN"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanJoin },
		description: "Who can join."},
	{name: "who_can_leave_group", goName: "WhoCanLeaveGroup",
		values:      []string{"ALL_MANAGERS_CAN_LEAVE", "ALL_MEMBERS_CAN_LEAVE", "NONE_CAN_LEAVE"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanLeaveGroup },
		description: "Who can leave."},
	{name: "who_can_moderate_content", goName: "WhoCanModerateContent",
		values:      []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "OWNERS_ONLY", "NONE"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanModerateContent },
		description: "Who can approve, lock, move and delete conversations."},
	{name: "who_can_moderate_members", goName: "WhoCanModerateMembers",
		values:      []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "OWNERS_ONLY", "NONE"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanModerateMembers },
		description: "Who can add, approve, ban and remove members."},
	{name: "who_can_post_message", goName: "WhoCanPostMessage",
		values: []string{"NONE_CAN_POST", "ALL_MANAGERS_CAN_POST", "ALL_MEMBERS_CAN_POST", "ALL_OWNERS_CAN_POST",
			"ALL_IN_DOMAIN_CAN_POST", "ANYONE_CAN_POST"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanPostMessage },
		description: "Who can post."},
	{name: "who_can_view_group", goName: "WhoCanViewGroup",
		values:      []string{"ANYONE_CAN_VIEW", "ALL_IN_DOMAIN_CAN_VIEW", "ALL_MEMBERS_CAN_VIEW", "ALL_MANAGERS_CAN_VIEW"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanViewGroup },
		description: "Who can read the messages."},
	{name: "who_can_view_membership", goName: "WhoCanViewMembership",
		values:      []string{"ALL_IN_DOMAIN_CAN_VIEW", "ALL_MEMBERS_CAN_VIEW", "ALL_MANAGERS_CAN_VIEW"},
		field:       func(g *groupssettings.Groups) *string { return &g.WhoCanViewMembership },
		description: "Who can see the members."},
}

type groupSettingsResource struct{ clientHolder }

func newGroupSettingsResource() resource.Resource { return &groupSettingsResource{} }

func (r *groupSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_settings"
}

func (r *groupSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": idAttribute("Address of the group."),
		"email": schema.StringAttribute{
			MarkdownDescription: "Address of the group, in lowercase. Use `googleworkspace_group.NAME.email`.",
			Required:            true,
			Validators:          []validator.String{emailValidator()},
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		},
	}
	for _, s := range groupSettings {
		if s.boolean {
			attrs[s.name] = schema.BoolAttribute{
				MarkdownDescription: s.description,
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			}
			continue
		}
		a := schema.StringAttribute{
			MarkdownDescription: s.description,
			Optional:            true,
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
		if s.values != nil {
			a.MarkdownDescription += " One of `" + strings.Join(s.values, "`, `") + "`."
			a.Validators = []validator.String{stringvalidator.OneOf(s.values...)}
		}
		attrs[s.name] = a
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The settings of a group: who can join, post and read, moderation and archiving. A setting that the " +
			"configuration leaves out keeps the value it has. Destroying this resource changes nothing in Google Workspace.",
		Attributes: attrs,
	}
}

// configuredSettings returns the settings that the configuration sets, by name, in the
// API's spelling.
func configuredSettings(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) map[string]string {
	out := map[string]string{}
	for _, s := range groupSettings {
		if s.boolean {
			var v types.Bool
			diags.Append(config.GetAttribute(ctx, path.Root(s.name), &v)...)
			if !v.IsNull() {
				out[s.name] = strconv.FormatBool(v.ValueBool())
			}
			continue
		}
		var v types.String
		diags.Append(config.GetAttribute(ctx, path.Root(s.name), &v)...)
		if !v.IsNull() {
			out[s.name] = v.ValueString()
		}
	}
	return out
}

func (s groupSetting) value(g *groupssettings.Groups) attr.Value {
	if s.boolean {
		return types.BoolValue(*s.field(g) == "true")
	}
	return types.StringValue(*s.field(g))
}

// write sends the configured settings, and fails when Google keeps another
// value: it overrides some settings depending on others.
func (r *groupSettingsResource) write(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) (string, *groupssettings.Groups) {
	var address types.String
	diags.Append(config.GetAttribute(ctx, path.Root("email"), &address)...)
	want := configuredSettings(ctx, config, diags)
	if diags.HasError() {
		return "", nil
	}
	email := address.ValueString()

	// The Groups Settings API learns about a new group later than the
	// Directory API does.
	if err := r.client.Settle(ctx, 1, func() (bool, error) {
		_, err := r.client.GetGroupSettings(ctx, email)
		return err == nil, err
	}); err != nil {
		diags.AddError("Cannot read the settings of the group "+email, err.Error())
		return "", nil
	}

	in := &groupssettings.Groups{}
	for _, s := range groupSettings {
		if v, ok := want[s.name]; ok {
			*s.field(in) = v
			in.ForceSendFields = append(in.ForceSendFields, s.goName)
		}
	}
	matches := func(g *groupssettings.Groups) (differing []string) {
		for _, s := range groupSettings {
			if v, ok := want[s.name]; ok && *s.field(g) != v {
				differing = append(differing, fmt.Sprintf("%s: asked for %q, Google has %q", s.name, v, *s.field(g)))
			}
		}
		return differing
	}

	var out *groupssettings.Groups
	var err error
	if len(want) == 0 {
		out, err = r.client.GetGroupSettings(ctx, email)
	} else {
		out, err = r.client.UpdateGroupSettings(ctx, email, in)
	}
	if err != nil {
		diags.AddError("Cannot change the settings of the group "+email, err.Error())
		return "", nil
	}
	if differing := matches(out); len(differing) > 0 {
		diags.AddError("Google did not apply every setting",
			fmt.Sprintf("Some settings of %s depend on each other or on the sharing settings of the account:\n\n  %s",
				email, strings.Join(differing, "\n  ")))
		return email, out
	}
	settled(r.client.Settle(ctx, 2, func() (bool, error) {
		got, err := r.client.GetGroupSettings(ctx, email)
		if err != nil {
			return false, err
		}
		return len(matches(got)) == 0, nil
	}), "the settings of "+email, diags)
	return email, out
}

// storeSettings writes every setting to the state.
func storeSettings(ctx context.Context, state *tfsdk.State, email string, g *groupssettings.Groups, diags *diag.Diagnostics) {
	diags.Append(state.SetAttribute(ctx, path.Root("id"), email)...)
	diags.Append(state.SetAttribute(ctx, path.Root("email"), email)...)
	for _, s := range groupSettings {
		diags.Append(state.SetAttribute(ctx, path.Root(s.name), s.value(g))...)
	}
}

func (r *groupSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	email, g := r.write(ctx, req.Config, &resp.Diagnostics)
	if g != nil {
		storeSettings(ctx, &resp.State, email, g, &resp.Diagnostics)
	}
}

func (r *groupSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var email types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("email"), &email)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := r.client.GetGroupSettings(ctx, email.ValueString())
	if workspace.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the settings of the group "+email.ValueString(), err.Error())
		return
	}
	storeSettings(ctx, &resp.State, email.ValueString(), g, &resp.Diagnostics)
}

// ModifyPlan marks the settings that are not configured as unknown when
// another one changes, because Google may change them along with it.
func (r *groupSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	configured := configuredSettings(ctx, req.Config, &resp.Diagnostics)
	for _, s := range groupSettings {
		if _, ok := configured[s.name]; ok {
			continue
		}
		var unknown attr.Value = types.StringUnknown()
		if s.boolean {
			unknown = types.BoolUnknown()
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(s.name), unknown)...)
	}
}

func (r *groupSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	email, g := r.write(ctx, req.Config, &resp.Diagnostics)
	if g != nil {
		storeSettings(ctx, &resp.State, email, g, &resp.Diagnostics)
	}
}

// Delete leaves the settings as they are: a group always has settings, and
// there is no record of what they were before.
func (r *groupSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *groupSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !emailPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Expected the address of a group in lowercase, got %q.", req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("email"), req, resp)
}
