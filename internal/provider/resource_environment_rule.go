package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EnvironmentRuleModel is the model for an environment protection rule.
// Fields intentionally omitted: Scope (it follows from organization_id and project_id), CreatedBy.
type EnvironmentRuleModel struct {
	ID                  types.String `tfsdk:"id"`
	OrganizationID      types.String `tfsdk:"organization_id"`
	ProjectID           types.String `tfsdk:"project_id"`
	EnvironmentName     types.String `tfsdk:"environment_name"`
	UserIDs             types.Set    `tfsdk:"user_ids"`
	TeamIDs             types.Set    `tfsdk:"team_ids"`
	ServiceAccountIDs   types.Set    `tfsdk:"service_account_ids"`
	RoleIDs             types.Set    `tfsdk:"role_ids"`
	ReleaseLifecycleIDs types.Set    `tfsdk:"release_lifecycle_ids"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*environmentRuleResource)(nil)
	_ resource.ResourceWithConfigure      = (*environmentRuleResource)(nil)
	_ resource.ResourceWithImportState    = (*environmentRuleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*environmentRuleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*environmentRuleResource)(nil)
)

// NewEnvironmentRuleResource is a helper function to simplify the provider implementation.
func NewEnvironmentRuleResource() resource.Resource {
	return &environmentRuleResource{}
}

type environmentRuleResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *environmentRuleResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_environment_rule"
}

func (t *environmentRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages an environment protection rule, which names the users, teams, service " +
		"accounts, roles and release lifecycles allowed to deploy to an environment."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the environment protection rule.",
				Description:         "String identifier of the environment protection rule.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization, for an organization rule, which applies to " +
					"the environments of that name in every project of the organization. " +
					"Exactly one of organization_id and project_id must be set.",
				Description: "The ID or PRN of the organization, for an organization rule, which applies to " +
					"the environments of that name in every project of the organization. " +
					"Exactly one of organization_id and project_id must be set.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project, for a project rule. " +
					"Exactly one of organization_id and project_id must be set.",
				Description: "The ID or PRN of the project, for a project rule. " +
					"Exactly one of organization_id and project_id must be set.",
				Optional: true,
				// The API cannot change the scope. ModifyPlan forces a replacement when it moves
				// to a different object.
			},
			"environment_name": schema.StringAttribute{
				MarkdownDescription: "The name of the environment the rule protects. An organization or project " +
					"has at most one rule per environment name.",
				Description: "The name of the environment the rule protects. An organization or project " +
					"has at most one rule per environment name.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"user_ids": environmentRuleSetAttribute(
				"The IDs or PRNs of the users allowed to deploy, for example prn:user:<username>."),
			"team_ids": environmentRuleSetAttribute(
				"The IDs or PRNs of the teams allowed to deploy, for example prn:team:<name>."),
			"service_account_ids": environmentRuleSetAttribute(
				"The IDs or PRNs of the service accounts allowed to deploy. They must belong to the rule's organization."),
			"role_ids": environmentRuleSetAttribute(
				"The IDs or PRNs of the roles allowed to deploy, for example prn:role:release_manager."),
			"release_lifecycle_ids": environmentRuleSetAttribute(
				"The IDs or PRNs of the release lifecycles allowed to deploy. They must belong to the rule's organization."),
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *environmentRuleResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when the scope moves to a different object. A switch
// between an ID and a PRN of the same organization or project is an in-place update.
func (t *environmentRuleResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

// environmentRuleSetAttribute returns the schema of one of the rule's lists of references.
func environmentRuleSetAttribute(description string) schema.SetAttribute {
	return schema.SetAttribute{
		ElementType:         types.StringType,
		MarkdownDescription: description,
		Description:         description,
		Optional:            true,
		Computed:            true,
		// Updated in place. Without a Default, removing the set from the configuration would
		// plan the prior set and leave it in Phobos.
		Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
	}
}

// environmentRuleLists holds the rule's lists of references as sent to the API.
type environmentRuleLists struct {
	users, teams, serviceAccounts, roles, releaseLifecycles []string
}

// lists reads the rule's lists of references from a plan.
func (t *environmentRuleResource) lists(ctx context.Context, m *EnvironmentRuleModel) (environmentRuleLists, diag.Diagnostics) {
	var (
		l         environmentRuleLists
		diags, d  diag.Diagnostics
		targets   = []*[]string{&l.users, &l.teams, &l.serviceAccounts, &l.roles, &l.releaseLifecycles}
		setValues = t.sets(m)
	)
	for i, s := range setValues {
		*targets[i], d = referenceSetValues(ctx, s)
		diags.Append(d...)
	}
	return l, diags
}

// sets returns the rule's lists of references.
func (t *environmentRuleResource) sets(m *EnvironmentRuleModel) []types.Set {
	return []types.Set{m.UserIDs, m.TeamIDs, m.ServiceAccountIDs, m.RoleIDs, m.ReleaseLifecycleIDs}
}

// ValidateConfig rejects at plan time a rule Phobos would refuse at apply: no scope or two, and a
// rule that allows nobody. A replacement deletes the old rule first, so a refusal at apply would
// leave the environment unprotected. A value unknown until apply is not checked.
func (t *environmentRuleResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config EnvironmentRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateScope(config.OrganizationID, config.ProjectID, true, &resp.Diagnostics)

	// Unset sets mean none (their defaults).
	total := 0
	for _, s := range t.sets(&config) {
		if s.IsUnknown() {
			return
		}
		total += len(s.Elements())
	}
	if total == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("user_ids"), "Environment protection rule allows nobody",
			"Set at least one of user_ids, team_ids, service_account_ids, role_ids and release_lifecycle_ids.")
	}
}

func (t *environmentRuleResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var rule EnvironmentRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &rule)...)
	if resp.Diagnostics.HasError() {
		return
	}

	l, d := t.lists(ctx, &rule)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope follows from which of organization_id and project_id is set.
	input := &pb.CreateEnvironmentRuleRequest{
		EnvironmentName:     rule.EnvironmentName.ValueString(),
		UserIds:             l.users,
		TeamIds:             l.teams,
		ServiceAccountIds:   l.serviceAccounts,
		RoleIds:             l.roles,
		ReleaseLifecycleIds: l.releaseLifecycles,
	}
	if isKnownValue(rule.OrganizationID) {
		input.OrganizationId = new(rule.OrganizationID.ValueString())
	}
	if isKnownValue(rule.ProjectID) {
		input.ProjectId = new(rule.ProjectID.ValueString())
	}

	created, err := t.client.EnvironmentRulesClient.CreateEnvironmentRule(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating environment protection rule",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.copyEnvironmentRuleKeepingPlanned(ctx, created, &rule)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, rule)...)
}

func (t *environmentRuleResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state EnvironmentRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.EnvironmentRulesClient.GetEnvironmentRuleByID(ctx,
		&pb.GetEnvironmentRuleByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading environment protection rule",
			err.Error(),
		)
		return
	}

	t.copyEnvironmentRule(found, &state)

	// The references are set here, not in copyEnvironmentRule: Read keeps or refreshes the
	// stored form, Create and Update keep the planned value. The scope's PRN is the parent of
	// the rule's own PRN. The API returns organization_id for a project rule too; the resource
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
	for _, s := range []struct {
		dest    *types.Set
		apiGIDs []string
		t       prnutil.Type
	}{
		{&state.UserIDs, found.UserIds, prnutil.TypeUser},
		{&state.TeamIDs, found.TeamIds, prnutil.TypeTeam},
		{&state.ServiceAccountIDs, found.ServiceAccountIds, prnutil.TypeServiceAccount},
		{&state.RoleIDs, found.RoleIds, prnutil.TypeRole},
		{&state.ReleaseLifecycleIDs, found.ReleaseLifecycleIds, prnutil.TypeReleaseLifecycle},
	} {
		*s.dest, d = keepOrRefreshResolveReferenceSet(ctx, t.client, *s.dest, s.apiGIDs, s.t)
		resp.Diagnostics.Append(d...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *environmentRuleResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan EnvironmentRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	l, d := t.lists(ctx, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope and environment_name force replacement, so they are not sent here. Every list
	// is sent, even an unchanged or empty one: the API leaves an absent list as it is and
	// replaces a present one, so an empty list clears it. No version is sent; the API ignores it.
	updated, err := t.client.EnvironmentRulesClient.UpdateEnvironmentRule(ctx,
		&pb.UpdateEnvironmentRuleRequest{
			Id:                  plan.ID.ValueString(),
			UserIds:             &pb.StringList{Values: l.users},
			TeamIds:             &pb.StringList{Values: l.teams},
			ServiceAccountIds:   &pb.StringList{Values: l.serviceAccounts},
			RoleIds:             &pb.StringList{Values: l.roles},
			ReleaseLifecycleIds: &pb.StringList{Values: l.releaseLifecycles},
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating environment protection rule",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.copyEnvironmentRuleKeepingPlanned(ctx, updated, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *environmentRuleResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state EnvironmentRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.EnvironmentRulesClient.DeleteEnvironmentRule(ctx,
		&pb.DeleteEnvironmentRuleRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting environment protection rule",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *environmentRuleResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyEnvironmentRuleKeepingPlanned copies a rule returned by Create or Update into the plan. The
// API acted on the planned references, so their planned form is kept; organization_id and
// project_id are not Computed, so they stay exactly as planned.
func (t *environmentRuleResource) copyEnvironmentRuleKeepingPlanned(ctx context.Context, src *pb.EnvironmentRule,
	dest *EnvironmentRuleModel,
) diag.Diagnostics {
	var diags, d diag.Diagnostics
	t.copyEnvironmentRule(src, dest)
	for _, s := range []struct {
		dest    *types.Set
		apiGIDs []string
	}{
		{&dest.UserIDs, src.UserIds},
		{&dest.TeamIDs, src.TeamIds},
		{&dest.ServiceAccountIDs, src.ServiceAccountIds},
		{&dest.RoleIDs, src.RoleIds},
		{&dest.ReleaseLifecycleIDs, src.ReleaseLifecycleIds},
	} {
		*s.dest, d = keepPlannedReferenceSet(ctx, *s.dest, s.apiGIDs)
		diags.Append(d...)
	}
	return diags
}

// copyEnvironmentRule copies the contents of a rule returned by Phobos into a Terraform plan
// or state. The references are set by the callers.
func (t *environmentRuleResource) copyEnvironmentRule(src *pb.EnvironmentRule, dest *EnvironmentRuleModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.EnvironmentName = types.StringValue(src.EnvironmentName)
}
