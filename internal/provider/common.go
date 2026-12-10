// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/solcreek/terraform-provider-googleworkspace/internal/workspace"
)

// Google writes the ID of an organizational unit in three ways: `id:03ph8a2z`
// in the Directory API, `03ph8a2z` in role assignments and `orgUnits/03ph8a2z`
// in policies. The provider uses the first everywhere and converts the others.
const orgUnitPrefix = "id:"

var (
	orgUnitIDPattern   = regexp.MustCompile(`^id:[A-Za-z0-9]+$`)
	orgUnitPathPattern = regexp.MustCompile(`^/`)
	numericPattern     = regexp.MustCompile(`^[0-9]+$`)
	objectIDPattern    = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	// Google lowercases addresses, so an uppercase one would never match.
	emailPattern = regexp.MustCompile(`^[^@\sA-Z]+@[^@\sA-Z]+$`)
)

func orgUnitIDValidator() validator.String {
	return stringvalidator.RegexMatches(orgUnitIDPattern, "must be the ID of an organizational unit, such as `id:03ph8a2z1234`")
}

func groupIDValidator() validator.String {
	return stringvalidator.RegexMatches(objectIDPattern, "must be the ID of a group, not its email address")
}

func emailValidator() validator.String {
	return stringvalidator.RegexMatches(emailPattern, "must be an email address in lowercase")
}

// clientHolder receives the client in Configure.
type clientHolder struct{ client *workspace.Client }

func (h *clientHolder) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	h.set(req.ProviderData, &resp.Diagnostics)
}

func (h *clientHolder) set(data any, diags *diag.Diagnostics) {
	if data == nil {
		return // the provider is not configured yet
	}
	client, ok := data.(*workspace.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *workspace.Client, got %T. This is a bug in the provider.", data))
		return
	}
	h.client = client
}

type dataSourceBase struct{ clientHolder }

func (b *dataSourceBase) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	b.set(req.ProviderData, &resp.Diagnostics)
}

func idAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: description,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

// deletionProtectionAttribute guards an object whose loss cannot be undone by
// creating it again.
func deletionProtectionAttribute(consequence string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: "Refuse to delete this object. Defaults to `true`, because " + consequence +
			" Apply `false` before destroying it.",
		Optional: true,
		Computed: true,
		Default:  booldefault.StaticBool(true),
	}
}

// importProtected gives an imported object the default protection. Left null, it
// would show every import as a change as well.
func importProtected(ctx context.Context, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("deletion_protection"), true)...)
}

// deletionProtected adds an error and returns true when the object may not be
// deleted.
func deletionProtected(protection types.Bool, what string, diags *diag.Diagnostics) bool {
	// Null in a state imported by v0.1.0: stay on the safe side.
	if protection.IsNull() || protection.ValueBool() {
		diags.AddError("Deletion protection is enabled",
			fmt.Sprintf("%s has `deletion_protection = true`, so it is not deleted. Set `deletion_protection = false`, "+
				"apply, and then destroy it.", what))
		return true
	}
	return false
}

// settled reports the outcome of waiting for a write to show up. The write
// itself succeeded, so not seeing it yet is a warning.
func settled(err error, what string, diags *diag.Diagnostics) {
	switch {
	case err == nil:
	case errors.Is(err, workspace.ErrNotSettled):
		diags.AddWarning("Change not visible yet",
			fmt.Sprintf("Google accepted the change to %s, but its API still returns the earlier state. "+
				"The next plan may show a difference that goes away by itself.", what))
	default:
		diags.AddWarning("Change not confirmed", fmt.Sprintf("The change to %s was accepted, but reading it back failed: %s", what, err))
	}
}

// alreadyExists explains a refusal to take over an object.
func alreadyExists(diags *diag.Diagnostics, what, address, importID string) {
	diags.AddError(what+" already exists",
		fmt.Sprintf("The provider does not take over what it did not create. To manage it, import it:\n\n  tofu import %s %s", address, importID))
}

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// orgUnitIDFrom converts any of Google's spellings to `id:...`.
func orgUnitIDFrom(s string) types.String {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "orgUnits/"), orgUnitPrefix)
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(orgUnitPrefix + s)
}

func bareOrgUnitID(id types.String) string {
	return strings.TrimPrefix(id.ValueString(), orgUnitPrefix)
}
