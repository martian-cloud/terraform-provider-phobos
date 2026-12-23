package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ApprovalRuleModel is the model for an approval rule.
// Fields intentionally omitted: Scope (it follows from organization_id and project_id), CreatedBy.
type ApprovalRuleModel struct {
	ID                types.String `tfsdk:"id"`
	OrganizationID    types.String `tfsdk:"organization_id"`
	ProjectID         types.String `tfsdk:"project_id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	ApprovalsRequired types.Int64  `tfsdk:"approvals_required"`
	UserIDs           types.Set    `tfsdk:"user_ids"`
	TeamIDs           types.Set    `tfsdk:"team_ids"`
	ServiceAccountIDs types.Set    `tfsdk:"service_account_ids"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*approvalRuleResource)(nil)
	_ resource.ResourceWithConfigure      = (*approvalRuleResource)(nil)
	_ resource.ResourceWithImportState    = (*approvalRuleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*approvalRuleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*approvalRuleResource)(nil)
)

// NewApprovalRuleResource is a helper function to simplify the provider implementation.
func NewApprovalRuleResource() resource.Resource {
	return &approvalRuleResource{}
}

type approvalRuleResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *approvalRuleResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_approval_rule"
}

func (t *approvalRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages an approval rule, which names the users, teams and service accounts " +
		"that can approve and how many approvals are required."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the approval rule.",
				Description:         "String identifier of the approval rule.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization, for an organization approval rule. " +
					"Exactly one of `organization_id` and `project_id` must be set.",
				Description: "The ID or PRN of the organization, for an organization approval rule. " +
					"Exactly one of organization_id and project_id must be set.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project, for a project approval rule. " +
					"Exactly one of `organization_id` and `project_id` must be set.",
				Description: "The ID or PRN of the project, for a project approval rule. " +
					"Exactly one of organization_id and project_id must be set.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the approval rule, unique within its organization or project. " +
					"Templates refer to the rule by its PRN, which contains the name.",
				Description: "The name of the approval rule, unique within its organization or project. " +
					"Templates refer to the rule by its PRN, which contains the name.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the approval rule.",
				Description:         "A description of the approval rule.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
			},
			"approvals_required": schema.Int64Attribute{
				MarkdownDescription: "The number of approvals required, at least 1. Without teams, it cannot be " +
					"more than the number of users and service accounts.",
				Description: "The number of approvals required, at least 1. Without teams, it cannot be " +
					"more than the number of users and service accounts.",
				Required: true,
				// The API cannot update it.
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.RequiresReplace(),
				},
			},
			"user_ids": schema.SetAttribute{
				ElementType: types.StringType,
				MarkdownDescription: "The IDs or PRNs of the users that can approve, for example " +
					"`prn:user:<username>`.",
				Description: "The IDs or PRNs of the users that can approve, for example " +
					"prn:user:<username>.",
				Optional: true,
				Computed: true,
				// Updated in place. Without a Default, removing the set from the configuration
				// would plan the prior set and leave it in Phobos.
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
			"team_ids": schema.SetAttribute{
				ElementType: types.StringType,
				MarkdownDescription: "The IDs or PRNs of the teams that can approve, for example " +
					"`prn:team:<name>`.",
				Description: "The IDs or PRNs of the teams that can approve, for example " +
					"prn:team:<name>.",
				Optional: true,
				Computed: true,
				// Updated in place. Without a Default, removing the set from the configuration
				// would plan the prior set and leave it in Phobos.
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
			"service_account_ids": schema.SetAttribute{
				ElementType: types.StringType,
				MarkdownDescription: "The IDs or PRNs of the service accounts that can approve. They must " +
					"belong to the rule's organization or project.",
				Description: "The IDs or PRNs of the service accounts that can approve. They must " +
					"belong to the rule's organization or project.",
				Optional: true,
				Computed: true,
				// Updated in place. Without a Default, removing the set from the configuration
				// would plan the prior set and leave it in Phobos.
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *approvalRuleResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig rejects at plan time an approval rule Phobos would refuse at apply: no scope or
// two, an invalid name or description, and a required approval count it could never reach. A
// replacement deletes the old rule first, so a refusal at apply would leave no rule. A value
// unknown until apply is not checked.
func (t *approvalRuleResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config ApprovalRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateScopeReferences(config.OrganizationID, config.ProjectID, true, &resp.Diagnostics)
	validatePhobosName(config.Name, path.Root("name"), &resp.Diagnostics)

	if isKnownValue(config.Description) && len(config.Description.ValueString()) > phobosMaxDescriptionLength {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Invalid description",
			fmt.Sprintf("The description cannot be longer than %d characters.", phobosMaxDescriptionLength))
	}

	if config.ApprovalsRequired.IsNull() || config.ApprovalsRequired.IsUnknown() {
		return
	}
	required := config.ApprovalsRequired.ValueInt64()
	if required < 1 {
		resp.Diagnostics.AddAttributeError(path.Root("approvals_required"), "Invalid approvals_required",
			"approvals_required must be at least 1.")
		return
	}

	// Phobos ignores teams in this check, since a team can have any number of members. Unset
	// sets mean none (their defaults).
	sets := []types.Set{config.UserIDs, config.TeamIDs, config.ServiceAccountIDs}
	for _, s := range sets {
		if s.IsUnknown() {
			return
		}
	}
	if len(config.TeamIDs.Elements()) == 0 &&
		required > int64(len(config.UserIDs.Elements())+len(config.ServiceAccountIDs.Elements())) {
		resp.Diagnostics.AddAttributeError(path.Root("approvals_required"), "Invalid approvals_required",
			"Without teams, approvals_required cannot be more than the number of users and service accounts.")
	}
}

// validatePhobosName rejects at plan time a name Phobos would refuse. A value unknown until
// apply is not checked.
func validatePhobosName(name types.String, p path.Path, diags *diag.Diagnostics) {
	if !isKnownValue(name) || phobosNameRegex.MatchString(name.ValueString()) {
		return
	}
	diags.AddAttributeError(p, "Invalid name",
		fmt.Sprintf("%q is not a valid name: use lowercase letters, digits, - and _, up to 64 characters, "+
			"starting and ending with a letter or a digit.", name.ValueString()))
}

// ModifyPlan forces a replacement only when the scope moves to a different object. A switch
// between an ID and a PRN of the same organization or project is an in-place update.
func (t *approvalRuleResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

func (t *approvalRuleResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var rule ApprovalRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &rule)...)
	if resp.Diagnostics.HasError() {
		return
	}

	userIDs, d := referenceSetValues(ctx, rule.UserIDs)
	resp.Diagnostics.Append(d...)
	teamIDs, d := referenceSetValues(ctx, rule.TeamIDs)
	resp.Diagnostics.Append(d...)
	serviceAccountIDs, d := referenceSetValues(ctx, rule.ServiceAccountIDs)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope follows from which of organization_id and project_id is set.
	input := &pb.CreateApprovalRuleRequest{
		Name:              rule.Name.ValueString(),
		Description:       rule.Description.ValueString(),
		ApprovalsRequired: int32(rule.ApprovalsRequired.ValueInt64()),
		UserIds:           userIDs,
		TeamIds:           teamIDs,
		ServiceAccountIds: serviceAccountIDs,
	}
	if isKnownValue(rule.OrganizationID) {
		input.OrganizationId = new(rule.OrganizationID.ValueString())
	}
	if isKnownValue(rule.ProjectID) {
		input.ProjectId = new(rule.ProjectID.ValueString())
	}

	created, err := t.client.ApprovalRulesClient.CreateApprovalRule(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating approval rule",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.keepPlanned(ctx, created, &rule)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, rule)...)
}

func (t *approvalRuleResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state ApprovalRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.ApprovalRulesClient.GetApprovalRuleByID(ctx,
		&pb.GetApprovalRuleByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading approval rule",
			err.Error(),
		)
		return
	}

	t.copyApprovalRule(found, &state)

	// The references are set here, not in copyApprovalRule: Read keeps or refreshes the stored
	// form, Create and Update keep the planned value. The scope's PRN is the parent of the
	// rule's own PRN. The API returns organization_id for a project rule too; the resource
	// sets only project_id then.
	parentPath := prnutil.MustParseAny(found.Metadata.Prn).ParentPath()
	if found.ProjectId != nil {
		state.OrganizationID = types.StringNull()
		state.ProjectID = keepOrRefresh(state.ProjectID, found.GetProjectId(), prnutil.TypeProject.Build(parentPath))
	} else {
		state.OrganizationID = keepOrRefresh(state.OrganizationID, found.OrganizationId,
			prnutil.TypeOrganization.Build(parentPath))
		state.ProjectID = types.StringNull()
	}

	var d diag.Diagnostics
	state.UserIDs, d = keepOrRefreshResolveReferenceSet(ctx, t.client, state.UserIDs, found.UserIds, prnutil.TypeUser)
	resp.Diagnostics.Append(d...)
	state.TeamIDs, d = keepOrRefreshResolveReferenceSet(ctx, t.client, state.TeamIDs, found.TeamIds, prnutil.TypeTeam)
	resp.Diagnostics.Append(d...)
	state.ServiceAccountIDs, d = keepOrRefreshResolveReferenceSet(ctx, t.client, state.ServiceAccountIDs,
		found.ServiceAccountIds, prnutil.TypeServiceAccount)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *approvalRuleResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan ApprovalRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	userIDs, d := referenceSetValues(ctx, plan.UserIDs)
	resp.Diagnostics.Append(d...)
	teamIDs, d := referenceSetValues(ctx, plan.TeamIDs)
	resp.Diagnostics.Append(d...)
	serviceAccountIDs, d := referenceSetValues(ctx, plan.ServiceAccountIDs)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope, name and approvals_required all force replacement, so they are not sent here.
	// Every list is sent, even an unchanged or empty one: the API leaves an absent list as it
	// is and replaces a present one, so an empty list clears it.
	updated, err := t.client.ApprovalRulesClient.UpdateApprovalRule(ctx,
		&pb.UpdateApprovalRuleRequest{
			Id:                plan.ID.ValueString(),
			Description:       new(plan.Description.ValueString()),
			UserIds:           &pb.StringList{Values: userIDs},
			TeamIds:           &pb.StringList{Values: teamIDs},
			ServiceAccountIds: &pb.StringList{Values: serviceAccountIDs},
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating approval rule",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.keepPlanned(ctx, updated, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *approvalRuleResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state ApprovalRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.ApprovalRulesClient.DeleteApprovalRule(ctx,
		&pb.DeleteApprovalRuleRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting approval rule",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *approvalRuleResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// keepPlanned copies an approval rule returned by Create or Update into the plan. The API acted
// on the planned references, so their planned form is kept; organization_id and project_id are
// not Computed, so they stay exactly as planned.
func (t *approvalRuleResource) keepPlanned(ctx context.Context, src *pb.ApprovalRule,
	dest *ApprovalRuleModel,
) diag.Diagnostics {
	var diags, d diag.Diagnostics
	t.copyApprovalRule(src, dest)
	dest.UserIDs, d = keepPlannedReferenceSet(ctx, dest.UserIDs, src.UserIds)
	diags.Append(d...)
	dest.TeamIDs, d = keepPlannedReferenceSet(ctx, dest.TeamIDs, src.TeamIds)
	diags.Append(d...)
	dest.ServiceAccountIDs, d = keepPlannedReferenceSet(ctx, dest.ServiceAccountIDs, src.ServiceAccountIds)
	diags.Append(d...)
	return diags
}

// copyApprovalRule copies the contents of an approval rule returned by Phobos into a Terraform
// plan or state. The references are set by the callers.
func (t *approvalRuleResource) copyApprovalRule(src *pb.ApprovalRule, dest *ApprovalRuleModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
	dest.ApprovalsRequired = types.Int64Value(int64(src.ApprovalsRequired))
}
