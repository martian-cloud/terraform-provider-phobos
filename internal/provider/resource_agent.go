package provider

import (
	"context"
	"fmt"
	"math"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// maximumAgentTags and maximumAgentTagLength are the limits Phobos puts on an agent's tags.
	maximumAgentTags      = 20
	maximumAgentTagLength = 50
)

// AgentModel is the model for an organization agent.
// Fields intentionally omitted: Type (always ORGANIZATION for a resource-created agent),
// CreatedBy, ServiceAccountId (never filled by the API; assignments are
// phobos_agent_service_account_assignment), and the sessions.
type AgentModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	OrganizationID  types.String `tfsdk:"organization_id"`
	Disabled        types.Bool   `tfsdk:"disabled"`
	RunUntaggedJobs types.Bool   `tfsdk:"run_untagged_jobs"`
	Tags            types.Set    `tfsdk:"tags"`
	JobLimit        types.Int64  `tfsdk:"job_limit"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*agentResource)(nil)
	_ resource.ResourceWithConfigure      = (*agentResource)(nil)
	_ resource.ResourceWithImportState    = (*agentResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*agentResource)(nil)
	_ resource.ResourceWithValidateConfig = (*agentResource)(nil)
)

// NewAgentResource is a helper function to simplify the provider implementation.
func NewAgentResource() resource.Resource {
	return &agentResource{}
}

type agentResource struct {
	client *client.Client
} // Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *agentResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_agent"
}

func (t *agentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages an organization agent."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the agent.",
				Description:         "String identifier of the agent.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the agent.",
				Description:         "The name of the agent.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the agent.",
				Description:         "A description of the agent.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
				// Can be updated in place, so no RequiresReplace plan modifier.
				Validators: []validator.String{
					stringvalidator.LengthAtMost(phobosMaxDescriptionLength),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization the agent belongs to.",
				Description:         "The ID or PRN of the organization the agent belongs to.",
				Required:            true,
				// The API has no update for the organization. ModifyPlan forces a replacement when
				// organization_id moves to a different organization; a switch between the
				// organization's ID and its PRN is an in-place update that only changes the stored form.
			},
			"disabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the agent is prevented from claiming jobs. Defaults to false.",
				Description:         "Whether the agent is prevented from claiming jobs. Defaults to false.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"run_untagged_jobs": schema.BoolAttribute{
				MarkdownDescription: "Whether the agent claims jobs that carry no tags. Defaults to false. An agent with no tags must set this to true.",
				Description:         "Whether the agent claims jobs that carry no tags. Defaults to false. An agent with no tags must set this to true.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(false),
			},
			"tags": schema.SetAttribute{
				ElementType:         types.StringType,
				MarkdownDescription: "Tags that route tagged jobs to this agent, at most 20 of up to 50 characters each. At least one is required unless run_untagged_jobs is true.",
				Description:         "Tags that route tagged jobs to this agent, at most 20 of up to 50 characters each. At least one is required unless run_untagged_jobs is true.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the tags from the configuration would plan the prior
				// set and leave them in Phobos. The update replaces the tags, even with none, so
				// clearing them is an in-place update.
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
			"job_limit": schema.Int64Attribute{
				MarkdownDescription: "The most jobs the agent runs at the same time. Defaults to 0, which means no limit.",
				Description:         "The most jobs the agent runs at the same time. Defaults to 0, which means no limit.",
				Optional:            true,
				Computed:            true,
				// 0 is what Phobos stores when no limit is set.
				Default: int64default.StaticInt64(0),
			},
		},
	}

}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *agentResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}

	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement when organization_id moves to a different organization.
// Unlike tharsis_runner, clearing the tags needs no replacement: UpdateAgent takes the tags in
// a wrapper message, so an empty list clears them.
func (t *agentResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
}

// ValidateConfig rejects at plan time what Phobos refuses at apply (internal/models/agent.go in
// phobos-api): an agent that could never claim a job (no tags and run_untagged_jobs not true),
// too many or too long tags, and a negative job limit. A failed create after a replacement's
// delete would leave no agent. A value unknown until apply is not checked.
func (t *agentResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config AgentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.JobLimit.IsUnknown() && !config.JobLimit.IsNull() {
		if v := config.JobLimit.ValueInt64(); v < 0 || v > math.MaxInt32 {
			resp.Diagnostics.AddAttributeError(path.Root("job_limit"), "Invalid job limit",
				fmt.Sprintf("job_limit must be between 0 (no limit) and %d, got %d.", math.MaxInt32, v))
		}

	}

	if config.Tags.IsUnknown() {
		return
	}

	tags := config.Tags.Elements()
	if len(tags) > maximumAgentTags {
		resp.Diagnostics.AddAttributeError(path.Root("tags"), "Too many agent tags",
			fmt.Sprintf("Phobos accepts at most %d tags per agent, got %d.", maximumAgentTags, len(tags)))
	}

	for _, tag := range tags {
		if s, ok := tag.(types.String); ok && isKnownValue(s) && len(s.ValueString()) > maximumAgentTagLength {
			resp.Diagnostics.AddAttributeError(path.Root("tags"), "Agent tag too long",
				fmt.Sprintf("The tag %q is longer than %d characters.", s.ValueString(), maximumAgentTagLength))
		}

	}

	if config.RunUntaggedJobs.IsUnknown() {
		return
	}

	// Unset tags means none, and unset run_untagged_jobs means false (their defaults).
	if len(tags) == 0 && !config.RunUntaggedJobs.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("tags"), "Agent has no way to claim jobs",
			"Set at least one tag in tags, or set run_untagged_jobs = true. Phobos refuses an agent "+
				"with neither, because it would never claim a job.")
	}

}

func (t *agentResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var agent AgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &agent)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tags, diags := agentTags(ctx, agent.Tags)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// CreateAgent takes the organization's name, not an ID, so the reference is resolved first.
	organization, err := t.client.OrganizationsClient.GetOrganizationByID(ctx,
		&pb.GetOrganizationByIdRequest{
			Id: agent.OrganizationID.ValueString(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error resolving organization",
			err.Error(),
		)
		return
	}

	created, err := t.client.AgentsClient.CreateAgent(ctx,
		&pb.CreateAgentRequest{
			Name:             agent.Name.ValueString(),
			Description:      agent.Description.ValueString(),
			OrganizationName: organization.Name,
			Disabled:         agent.Disabled.ValueBool(),
			RunUntaggedJobs:  agent.RunUntaggedJobs.ValueBool(),
			JobLimit:         int32(agent.JobLimit.ValueInt64()),
			Tags:             tags,
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating agent",
			err.Error(),
		)
		return
	}

	plannedOrganizationID := agent.OrganizationID
	resp.Diagnostics.Append(t.copyAgent(ctx, created, &agent)...)
	// The API acted on the planned reference, so the planned form is kept.
	agent.OrganizationID = keepPlanned(plannedOrganizationID, created.GetOrganizationId())
	resp.Diagnostics.Append(resp.State.Set(ctx, agent)...)
}

func (t *agentResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state AgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.AgentsClient.GetAgentByID(ctx,
		&pb.GetAgentByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading agent",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.copyAgent(ctx, found, &state)...)
	// organization_id is set here, not in copyAgent: Read keeps or refreshes the stored form,
	// Create and Update keep the planned value.
	state.OrganizationID = keepOrRefresh(state.OrganizationID, found.GetOrganizationId(),
		prnutil.TypeOrganization.Build(prnutil.MustParseAny(found.Metadata.Prn).ParentPath()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *agentResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan AgentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tags, diags := agentTags(ctx, plan.Tags)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name and organization_id both force replacement, so they are not sent here. The tags are
	// always sent: the wrapper replaces them, and an empty list clears them.
	updated, err := t.client.AgentsClient.UpdateAgent(ctx,
		&pb.UpdateAgentRequest{
			Id:              plan.ID.ValueString(),
			Description:     new(plan.Description.ValueString()),
			Disabled:        new(plan.Disabled.ValueBool()),
			RunUntaggedJobs: new(plan.RunUntaggedJobs.ValueBool()),
			JobLimit:        new(int32(plan.JobLimit.ValueInt64())),
			Tags:            &pb.StringList{Values: tags},
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating agent",
			err.Error(),
		)
		return
	}

	plannedOrganizationID := plan.OrganizationID
	resp.Diagnostics.Append(t.copyAgent(ctx, updated, &plan)...)
	// The API acted on the planned reference, so the planned form is kept.
	plan.OrganizationID = keepPlanned(plannedOrganizationID, updated.GetOrganizationId())
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *agentResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state AgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.AgentsClient.DeleteAgent(ctx,
		&pb.DeleteAgentRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting agent",
			err.Error(),
		)
	}

}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *agentResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// agentTags returns the tags of a plan as a list, empty when there are none.
func agentTags(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	tags := []string{}

	var diags diag.Diagnostics
	if !set.IsNull() && !set.IsUnknown() {
		diags = set.ElementsAs(ctx, &tags, false)
	}

	return tags, diags
}

// copyAgent copies the contents of an agent returned by Phobos into a Terraform plan or state.
// organization_id is set by the callers.
func (t *agentResource) copyAgent(ctx context.Context, src *pb.Agent, dest *AgentModel) (diags diag.Diagnostics) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
	dest.Disabled = types.BoolValue(src.Disabled)
	dest.RunUntaggedJobs = types.BoolValue(src.RunUntaggedJobs)
	dest.JobLimit = types.Int64Value(int64(src.JobLimit))

	// No tags is an empty set, not null: it must match the empty-set default that an unset
	// tags attribute plans.
	tags := src.Tags
	if tags == nil {
		tags = []string{}

	}

	tagSet, d := types.SetValueFrom(ctx, types.StringType, tags)
	diags = append(diags, d...)
	dest.Tags = tagSet

	return diags
}
