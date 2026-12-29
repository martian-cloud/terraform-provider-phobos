package provider

import (
	"context"
	"errors"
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
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// defaultPipelineTokenSubClaimExpression is what Phobos uses, and returns, when a project
// has no custom pipeline token sub claim expression.
const defaultPipelineTokenSubClaimExpression = "${project_prn}"

// pipelineTokenSubClaimExpressionMaxLength is the longest pipeline token sub claim expression
// Phobos accepts (phobos-api internal/models/project.go).
const pipelineTokenSubClaimExpressionMaxLength = 256

// ProjectModel is the model for a project.
// Fields intentionally omitted: CreatedBy.
type ProjectModel struct {
	ID                              types.String `tfsdk:"id"`
	Name                            types.String `tfsdk:"name"`
	Description                     types.String `tfsdk:"description"`
	OrganizationID                  types.String `tfsdk:"organization_id"`
	PipelineTokenSubClaimExpression types.String `tfsdk:"pipeline_token_sub_claim_expression"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*projectResource)(nil)
	_ resource.ResourceWithConfigure      = (*projectResource)(nil)
	_ resource.ResourceWithImportState    = (*projectResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*projectResource)(nil)
	_ resource.ResourceWithValidateConfig = (*projectResource)(nil)
)

// NewProjectResource is a helper function to simplify the provider implementation.
func NewProjectResource() resource.Resource {
	return &projectResource{}
}

type projectResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *projectResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_project"
}

func (t *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a project."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the project.",
				Description:         "String identifier of the project.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the project.",
				Description:         "The name of the project.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the project.",
				Description:         "A description of the project.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.LengthAtMost(phobosMaxDescriptionLength),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization the project belongs to.",
				Description:         "The ID or PRN of the organization the project belongs to.",
				Required:            true,
				// The API has no update for the organization. ModifyPlan forces a replacement when
				// organization_id moves to a different organization; a switch between the
				// organization's ID and its PRN is an in-place update that only changes the stored form.
			},
			"pipeline_token_sub_claim_expression": schema.StringAttribute{
				MarkdownDescription: "The expression that builds the sub claim of the project's pipeline tokens. " +
					"It must equal or start with ${project_prn}/; in a Terraform string, write $${project_prn}. " +
					"Defaults to ${project_prn}.",
				Description: "The expression that builds the sub claim of the project's pipeline tokens. " +
					"It must equal or start with ${project_prn}/; in a Terraform string, write $${project_prn}. " +
					"Defaults to ${project_prn}.",
				Optional: true,
				Computed: true,
				// Removing the expression from the configuration plans the default, so the update resets it.
				Default: stringdefault.StaticString(defaultPipelineTokenSubClaimExpression),
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *projectResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when organization_id moves to a different object. A
// switch between an ID and a PRN of the same organization is an in-place update.
func (t *projectResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
}

// ValidateConfig rejects at plan time a pipeline token sub claim expression Phobos refuses at
// apply (internal/models/project.go in phobos-api): longer than 256 characters, or neither
// equal to ${project_prn} nor starting with ${project_prn}/. Phobos also evaluates the HCL
// expression, which is left to the API. A value unknown until apply is not checked.
func (t *projectResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config ProjectModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !isKnownValue(config.PipelineTokenSubClaimExpression) {
		return
	}
	v := config.PipelineTokenSubClaimExpression.ValueString()
	if len(v) > pipelineTokenSubClaimExpressionMaxLength {
		resp.Diagnostics.AddAttributeError(path.Root("pipeline_token_sub_claim_expression"),
			"Invalid pipeline token sub claim expression",
			fmt.Sprintf("The expression cannot be longer than %d characters.", pipelineTokenSubClaimExpressionMaxLength))
	}
	if v != defaultPipelineTokenSubClaimExpression && !strings.HasPrefix(v, defaultPipelineTokenSubClaimExpression+"/") {
		resp.Diagnostics.AddAttributeError(path.Root("pipeline_token_sub_claim_expression"),
			"Invalid pipeline token sub claim expression",
			fmt.Sprintf("The expression must equal %[1]s or start with %[1]s/. In a Terraform string, write $%[1]s.",
				defaultPipelineTokenSubClaimExpression))
	}
}

func (t *projectResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var project ProjectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &project)...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := t.client.ProjectsClient.CreateProject(ctx,
		&pb.CreateProjectRequest{
			Name:        project.Name.ValueString(),
			Description: project.Description.ValueString(),
			OrgId:       project.OrganizationID.ValueString(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating project",
			err.Error(),
		)
		return
	}

	// The create request has no sub claim expression, so a configured one is set with an update.
	if v := project.PipelineTokenSubClaimExpression.ValueString(); v != created.PipelineTokenSubClaimExpression {
		created, err = t.client.ProjectsClient.UpdateProject(ctx,
			&pb.UpdateProjectRequest{
				Id:                              created.Metadata.Id,
				PipelineTokenSubClaimExpression: new(v),
			})
		if err != nil {
			// Delete the project just created, so it is not left behind outside the state and a
			// corrected apply can create it again.
			if _, dErr := t.client.ProjectsClient.DeleteProject(ctx,
				&pb.DeleteProjectRequest{Id: created.Metadata.Id}); dErr != nil {
				err = errors.Join(err, fmt.Errorf("deleting the project %s: %w", created.Metadata.Id, dErr))
			}
			resp.Diagnostics.AddError(
				"Error setting the project's pipeline token sub claim expression",
				err.Error(),
			)
			return
		}
	}

	plannedOrganizationID := project.OrganizationID
	t.copyProject(created, &project)
	// The API acted on the planned reference, so the planned form is kept.
	project.OrganizationID = keepPlanned(plannedOrganizationID, created.OrgId)
	resp.Diagnostics.Append(resp.State.Set(ctx, project)...)
}

func (t *projectResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state ProjectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.ProjectsClient.GetProjectByID(ctx,
		&pb.GetProjectByIdRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading project",
			err.Error(),
		)
		return
	}

	t.copyProject(found, &state)
	// organization_id is set here, not in copyProject: Read keeps or refreshes the stored form,
	// Create and Update keep the planned value.
	state.OrganizationID = keepOrRefresh(state.OrganizationID, found.OrgId,
		prnutil.TypeOrganization.Build(prnutil.MustParseAny(found.Metadata.Prn).ParentPath()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *projectResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan ProjectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name and organization_id both force replacement, so they are not sent here.
	updated, err := t.client.ProjectsClient.UpdateProject(ctx,
		&pb.UpdateProjectRequest{
			Id:                              plan.ID.ValueString(),
			Description:                     new(plan.Description.ValueString()),
			PipelineTokenSubClaimExpression: new(plan.PipelineTokenSubClaimExpression.ValueString()),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating project",
			err.Error(),
		)
		return
	}

	plannedOrganizationID := plan.OrganizationID
	t.copyProject(updated, &plan)
	// The API acted on the planned reference, so the planned form is kept.
	plan.OrganizationID = keepPlanned(plannedOrganizationID, updated.OrgId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *projectResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state ProjectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.ProjectsClient.DeleteProject(ctx,
		&pb.DeleteProjectRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting project",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *projectResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyProject copies the contents of a project returned by Phobos into a Terraform plan or
// state. organization_id is set by the callers.
func (t *projectResource) copyProject(src *pb.Project, dest *ProjectModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
	dest.PipelineTokenSubClaimExpression = types.StringValue(src.PipelineTokenSubClaimExpression)
}
