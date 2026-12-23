package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EnvironmentModel is the model for an environment.
// Fields intentionally omitted: CreatedBy, and the current, previous and in-progress
// deployment IDs, which change with every deployment outside Terraform.
type EnvironmentModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	ProjectID   types.String `tfsdk:"project_id"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*environmentResource)(nil)
	_ resource.ResourceWithConfigure      = (*environmentResource)(nil)
	_ resource.ResourceWithImportState    = (*environmentResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*environmentResource)(nil)
	_ resource.ResourceWithValidateConfig = (*environmentResource)(nil)
)

// NewEnvironmentResource is a helper function to simplify the provider implementation.
func NewEnvironmentResource() resource.Resource {
	return &environmentResource{}
}

type environmentResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *environmentResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_environment"
}

func (t *environmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages an environment of a project."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the environment.",
				Description:         "String identifier of the environment.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the environment.",
				Description:         "The name of the environment.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the environment.",
				Description:         "A description of the environment.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project the environment belongs to.",
				Description:         "The ID or PRN of the project the environment belongs to.",
				Required:            true,
				// The API has no update for the project. ModifyPlan forces a replacement when
				// project_id moves to a different project; a switch between the project's ID
				// and its PRN is an in-place update that only changes the stored form.
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *environmentResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when project_id moves to a different object. A
// switch between an ID and a PRN of the same project is an in-place update.
func (t *environmentResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

// ValidateConfig rejects at plan time a name or description Phobos refuses at apply
// (internal/models/environment.go in phobos-api). A rename replaces the environment, and a
// failed create after the delete would leave no environment. A value unknown until apply is
// not checked.
func (t *environmentResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	validateNameAndDescription(ctx, req.Config, &resp.Diagnostics)
}

func (t *environmentResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var environment EnvironmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &environment)...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := t.client.EnvironmentsClient.CreateEnvironment(ctx,
		&pb.CreateEnvironmentRequest{
			Name:        environment.Name.ValueString(),
			Description: environment.Description.ValueString(),
			ProjectId:   environment.ProjectID.ValueString(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating environment",
			err.Error(),
		)
		return
	}

	plannedProjectID := environment.ProjectID
	t.copyEnvironment(created, &environment)
	// The API acted on the planned reference, so the planned form is kept.
	environment.ProjectID = keepPlanned(plannedProjectID, created.ProjectId)
	resp.Diagnostics.Append(resp.State.Set(ctx, environment)...)
}

func (t *environmentResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state EnvironmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.EnvironmentsClient.GetEnvironmentByID(ctx,
		&pb.GetEnvironmentByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading environment",
			err.Error(),
		)
		return
	}

	t.copyEnvironment(found, &state)
	// project_id is set here, not in copyEnvironment: Read keeps or refreshes the stored form,
	// Create and Update keep the planned value. The environment's PRN is
	// prn:environment:<org>/<project>/<name>, so its parent path is the project's path.
	state.ProjectID = keepOrRefresh(state.ProjectID, found.ProjectId,
		prnutil.TypeProject.Build(prnutil.MustParseAny(found.Metadata.Prn).ParentPath()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *environmentResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan EnvironmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name and project_id both force replacement, so they are not sent here.
	updated, err := t.client.EnvironmentsClient.UpdateEnvironment(ctx,
		&pb.UpdateEnvironmentRequest{
			Id:          plan.ID.ValueString(),
			Description: new(plan.Description.ValueString()),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating environment",
			err.Error(),
		)
		return
	}

	plannedProjectID := plan.ProjectID
	t.copyEnvironment(updated, &plan)
	// The API acted on the planned reference, so the planned form is kept.
	plan.ProjectID = keepPlanned(plannedProjectID, updated.ProjectId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *environmentResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state EnvironmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.EnvironmentsClient.DeleteEnvironment(ctx,
		&pb.DeleteEnvironmentRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting environment",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *environmentResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyEnvironment copies the contents of an environment returned by Phobos into a Terraform
// plan or state. project_id is set by the callers.
func (t *environmentResource) copyEnvironment(src *pb.Environment, dest *EnvironmentModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
}
