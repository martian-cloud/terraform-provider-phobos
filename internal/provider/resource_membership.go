package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MembershipModel is the model for a membership.
// Fields intentionally omitted: Scope (it follows from organization_id and project_id).
type MembershipModel struct {
	ID               types.String `tfsdk:"id"`
	RoleID           types.String `tfsdk:"role_id"`
	UserID           types.String `tfsdk:"user_id"`
	TeamID           types.String `tfsdk:"team_id"`
	ServiceAccountID types.String `tfsdk:"service_account_id"`
	OrganizationID   types.String `tfsdk:"organization_id"`
	ProjectID        types.String `tfsdk:"project_id"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*membershipResource)(nil)
	_ resource.ResourceWithConfigure      = (*membershipResource)(nil)
	_ resource.ResourceWithImportState    = (*membershipResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*membershipResource)(nil)
	_ resource.ResourceWithValidateConfig = (*membershipResource)(nil)
)

// membershipReferences are the reference attributes the API cannot update, with the type
// each one names. ModifyPlan replaces the membership when one moves to a different object.
var membershipReferences = []struct {
	attr string
	t    prnutil.Type
}{
	{"user_id", prnutil.TypeUser},
	{"team_id", prnutil.TypeTeam},
	{"service_account_id", prnutil.TypeServiceAccount},
	{"organization_id", prnutil.TypeOrganization},
	{"project_id", prnutil.TypeProject},
}

// NewMembershipResource is a helper function to simplify the provider implementation.
func NewMembershipResource() resource.Resource {
	return &membershipResource{}
}

type membershipResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *membershipResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_membership"
}

func (t *membershipResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a membership, which gives a user, team or service account a role in an " +
		"organization, a project or globally."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the membership.",
				Description:         "String identifier of the membership.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"role_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the role, for example `prn:role:developer`.",
				Description:         "The ID or PRN of the role, for example prn:role:developer.",
				Required:            true,
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"user_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the user, for example `prn:user:<username>`. " +
					"Exactly one of `user_id`, `team_id` and `service_account_id` must be set.",
				Description: "The ID or PRN of the user, for example prn:user:<username>. " +
					"Exactly one of user_id, team_id and service_account_id must be set.",
				Optional: true,
				// The API cannot change the member. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"team_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the team, for example `prn:team:<name>`. " +
					"Exactly one of `user_id`, `team_id` and `service_account_id` must be set.",
				Description: "The ID or PRN of the team, for example prn:team:<name>. " +
					"Exactly one of user_id, team_id and service_account_id must be set.",
				Optional: true,
				// The API cannot change the member. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"service_account_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the service account. " +
					"Exactly one of `user_id`, `team_id` and `service_account_id` must be set.",
				Description: "The ID or PRN of the service account. " +
					"Exactly one of user_id, team_id and service_account_id must be set.",
				Optional: true,
				// The API cannot change the member. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization, for an organization membership. " +
					"Conflicts with `project_id`. With neither set, the membership is global.",
				Description: "The ID or PRN of the organization, for an organization membership. " +
					"Conflicts with project_id. With neither set, the membership is global.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project, for a project membership. " +
					"Conflicts with `organization_id`. With neither set, the membership is global.",
				Description: "The ID or PRN of the project, for a project membership. " +
					"Conflicts with organization_id. With neither set, the membership is global.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *membershipResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig rejects at plan time what CreateMembership refuses: anything but exactly one
// principal, and both organization_id and project_id. A value unknown until apply is not checked.
func (t *membershipResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config MembershipModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	principals := []types.String{config.UserID, config.TeamID, config.ServiceAccountID}
	set, unknown := 0, false
	for _, p := range principals {
		switch {
		case p.IsUnknown():
			unknown = true
		case !p.IsNull():
			set++
		}
	}
	if !unknown && set != 1 {
		resp.Diagnostics.AddAttributeError(path.Root("user_id"), "Invalid membership principal",
			"Exactly one of user_id, team_id and service_account_id must be set.")
	}

	validateScopeReferences(config.OrganizationID, config.ProjectID, false, &resp.Diagnostics)
}

// validateScopeReferences checks the scope of an object that takes an optional organization_id
// and project_id: at most one of them, and at least one when requireOne is set (the object has
// no global scope). A value unknown until apply is not checked.
func validateScopeReferences(organizationID, projectID types.String, requireOne bool, diags *diag.Diagnostics) {
	if organizationID.IsUnknown() || projectID.IsUnknown() {
		return
	}
	switch {
	case !organizationID.IsNull() && !projectID.IsNull():
		diags.AddAttributeError(path.Root("project_id"), "Conflicting scope",
			"Only one of organization_id and project_id may be set.")
	case requireOne && organizationID.IsNull() && projectID.IsNull():
		diags.AddAttributeError(path.Root("organization_id"), "Missing scope",
			"One of organization_id and project_id must be set.")
	}
}

// ModifyPlan forces a replacement only when the member or the scope moves to a different
// object. A switch between an ID and a PRN of the same object is an in-place update.
func (t *membershipResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	for _, r := range membershipReferences {
		requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root(r.attr), r.t)
	}
}

func (t *membershipResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var membership MembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &membership)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope follows from which of organization_id and project_id is set; neither is global.
	input := &pb.CreateMembershipRequest{
		RoleId: membership.RoleID.ValueString(),
	}
	if isKnownValue(membership.UserID) {
		input.UserId = new(membership.UserID.ValueString())
	}
	if isKnownValue(membership.TeamID) {
		input.TeamId = new(membership.TeamID.ValueString())
	}
	if isKnownValue(membership.ServiceAccountID) {
		input.ServiceAccountId = new(membership.ServiceAccountID.ValueString())
	}
	if isKnownValue(membership.OrganizationID) {
		input.OrganizationId = new(membership.OrganizationID.ValueString())
	}
	if isKnownValue(membership.ProjectID) {
		input.ProjectId = new(membership.ProjectID.ValueString())
	}

	created, err := t.client.MembershipsClient.CreateMembership(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating membership",
			err.Error(),
		)
		return
	}

	t.keepPlannedReferences(created, &membership)
	resp.Diagnostics.Append(resp.State.Set(ctx, membership)...)
}

func (t *membershipResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state MembershipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.MembershipsClient.GetMembershipByID(ctx,
		&pb.GetMembershipByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading membership",
			err.Error(),
		)
		return
	}

	// Read keeps or refreshes the stored form of each reference, Create and Update keep the
	// planned value. The response carries only Global IDs, except for the scope, whose PRN is
	// the parent of the membership's own PRN.
	state.ID = types.StringValue(found.Metadata.Id)
	state.RoleID = keepOrRefreshResolve(ctx, t.client, state.RoleID, found.RoleId, prnutil.TypeRole)
	state.UserID = t.refreshOptional(ctx, state.UserID, found.UserId, prnutil.TypeUser)
	state.TeamID = t.refreshOptional(ctx, state.TeamID, found.TeamId, prnutil.TypeTeam)
	state.ServiceAccountID = t.refreshOptional(ctx, state.ServiceAccountID, found.ServiceAccountId,
		prnutil.TypeServiceAccount)

	parentPath := prnutil.MustParseAny(found.Metadata.Prn).ParentPath()
	switch {
	case found.ProjectId != nil:
		state.OrganizationID = types.StringNull()
		state.ProjectID = keepOrRefresh(state.ProjectID, found.GetProjectId(), prnutil.TypeProject.Build(parentPath))
	case found.OrganizationId != nil:
		state.OrganizationID = keepOrRefresh(state.OrganizationID, found.GetOrganizationId(),
			prnutil.TypeOrganization.Build(parentPath))
		state.ProjectID = types.StringNull()
	default:
		state.OrganizationID = types.StringNull()
		state.ProjectID = types.StringNull()
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// refreshOptional is keepOrRefreshResolve for an optional reference: no value in the API
// response means none in state.
func (t *membershipResource) refreshOptional(ctx context.Context, stored types.String,
	apiGID *string, typ prnutil.Type,
) types.String {
	if apiGID == nil {
		return types.StringNull()
	}
	return keepOrRefreshResolve(ctx, t.client, stored, *apiGID, typ)
}

func (t *membershipResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan MembershipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The role is the only field the API can update. Every other change is a replacement, or a
	// switch between an ID and a PRN of the same object that only changes the stored form.
	// Updating to the same role is a no-op in the API.
	updated, err := t.client.MembershipsClient.UpdateMembership(ctx,
		&pb.UpdateMembershipRequest{
			Id:     plan.ID.ValueString(),
			RoleId: plan.RoleID.ValueString(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating membership",
			err.Error(),
		)
		return
	}

	t.keepPlannedReferences(updated, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *membershipResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state MembershipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.MembershipsClient.DeleteMembership(ctx,
		&pb.DeleteMembershipRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting membership",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *membershipResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// keepPlannedReferences copies a membership returned by Create or Update into the plan. The
// API acted on the planned references, so their planned form is kept. The optional ones are
// not Computed: an unset one stays null, whatever the API returns for it.
func (t *membershipResource) keepPlannedReferences(src *pb.Membership, dest *MembershipModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.RoleID = keepPlanned(dest.RoleID, src.RoleId)
}
