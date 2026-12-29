package provider

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ReleaseLifecycleModel is the model for a release lifecycle.
// Fields intentionally omitted: CreatedBy, Scope (follows from organization_id and project_id).
type ReleaseLifecycleModel struct {
	ID                  types.String `tfsdk:"id"`
	OrganizationID      types.String `tfsdk:"organization_id"`
	ProjectID           types.String `tfsdk:"project_id"`
	Name                types.String `tfsdk:"name"`
	HCLData             types.String `tfsdk:"hcl_data"`
	LifecycleTemplateID types.String `tfsdk:"lifecycle_template_id"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*releaseLifecycleResource)(nil)
	_ resource.ResourceWithConfigure      = (*releaseLifecycleResource)(nil)
	_ resource.ResourceWithImportState    = (*releaseLifecycleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*releaseLifecycleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*releaseLifecycleResource)(nil)
)

// NewReleaseLifecycleResource is a helper function to simplify the provider implementation.
func NewReleaseLifecycleResource() resource.Resource {
	return &releaseLifecycleResource{}
}

type releaseLifecycleResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *releaseLifecycleResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_release_lifecycle"
}

func (t *releaseLifecycleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a release lifecycle and its lifecycle template."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the release lifecycle.",
				Description:         "String identifier of the release lifecycle.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization of an organization release lifecycle. " +
					"Set exactly one of organization_id and project_id.",
				Description: "The ID or PRN of the organization of an organization release lifecycle. " +
					"Set exactly one of organization_id and project_id.",
				Optional: true,
				// The API has no update for the scope. ModifyPlan forces a replacement when the
				// reference moves to a different organization, or is set or removed.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project of a project release lifecycle. " +
					"Set exactly one of organization_id and project_id.",
				Description: "The ID or PRN of the project of a project release lifecycle. " +
					"Set exactly one of organization_id and project_id.",
				Optional: true,
				// Same as organization_id.
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the release lifecycle.",
				Description:         "The name of the release lifecycle.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"hcl_data": schema.StringAttribute{
				MarkdownDescription: "The HCL content of the release lifecycle's lifecycle template.",
				Description:         "The HCL content of the release lifecycle's lifecycle template.",
				Required:            true,
				// A change uploads a new lifecycle template and points the lifecycle at it, in place.
			},
			"lifecycle_template_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the lifecycle template holding hcl_data. It changes with every change of hcl_data.",
				Description:         "The ID of the lifecycle template holding hcl_data. It changes with every change of hcl_data.",
				Computed:            true,
				// Unknown in the plan only when hcl_data changes (see ModifyPlan).
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *releaseLifecycleResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when organization_id or project_id moves to a different
// object, and marks lifecycle_template_id unknown when hcl_data changes.
func (t *releaseLifecycleResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)

	// Only relevant on update: no prior state on create, nothing to do on destroy.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("hcl_data"), &state)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("hcl_data"), &plan)...)
	if resp.Diagnostics.HasError() || state.Equal(plan) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("lifecycle_template_id"), types.StringUnknown())...)
}

// createLifecycleTemplate creates a lifecycle template in the release lifecycle's scope and
// uploads hcl_data to it. It returns the template's ID.
func (t *releaseLifecycleResource) createLifecycleTemplate(ctx context.Context, lifecycle ReleaseLifecycleModel) (string, error) {
	// The scope is always sent: an unset proto enum is GLOBAL.
	toCreate := &pb.CreateLifecycleTemplateRequest{Scope: pb.ScopeType_ORGANIZATION}
	if isKnownValue(lifecycle.ProjectID) {
		toCreate.Scope = pb.ScopeType_PROJECT
		toCreate.ProjectId = new(lifecycle.ProjectID.ValueString())
	} else {
		toCreate.OrgId = new(lifecycle.OrganizationID.ValueString())
	}

	created, err := t.client.LifecycleTemplatesClient.CreateLifecycleTemplate(ctx, toCreate)
	if err != nil {
		return "", err
	}

	stream, err := t.client.LifecycleTemplatesClient.UploadLifecycleTemplate(ctx)
	if err != nil {
		return "", err
	}
	if err = stream.Send(&pb.UploadLifecycleTemplateRequest{
		Data: &pb.UploadLifecycleTemplateRequest_Info{Info: &pb.UploadLifecycleTemplateMetadata{Id: created.Metadata.Id}},
	}); err != nil {
		return "", err
	}
	if err = sendInChunks([]byte(lifecycle.HCLData.ValueString()), func(chunk []byte) error {
		return stream.Send(&pb.UploadLifecycleTemplateRequest{
			Data: &pb.UploadLifecycleTemplateRequest_ChunkData{ChunkData: chunk},
		})
	}); err != nil {
		return "", err
	}
	if _, err = stream.CloseAndRecv(); err != nil {
		return "", err
	}
	return created.Metadata.Id, nil
}

// readData downloads the HCL content of a lifecycle template.
func (t *releaseLifecycleResource) readData(ctx context.Context, id string) (string, error) {
	stream, err := t.client.LifecycleTemplatesClient.GetLifecycleTemplateData(ctx,
		&pb.GetLifecycleTemplateDataRequest{Id: id})
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	for {
		chunk, rErr := stream.Recv()
		if errors.Is(rErr, io.EOF) {
			return buf.String(), nil
		}
		if rErr != nil {
			return "", rErr
		}
		buf.Write(chunk.ChunkData)
	}
}

// ValidateConfig rejects at plan time what Phobos would refuse at apply: both or neither of
// organization_id and project_id (a release lifecycle has no global scope), and HCL that does not
// decode. Bad HCL fails only after its lifecycle template is uploaded, and a lifecycle template can
// never be deleted. A value unknown until apply is not checked.
func (t *releaseLifecycleResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var cfg ReleaseLifecycleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateScope(cfg.OrganizationID, cfg.ProjectID, true, &resp.Diagnostics)
	if isKnownValue(cfg.HCLData) {
		if _, _, err := config.NewLifecycleTemplate(bytes.NewReader([]byte(cfg.HCLData.ValueString())),
			validationContextBuilder); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("hcl_data"), "Invalid lifecycle template", err.Error())
		}
	}
}

func (t *releaseLifecycleResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var lifecycle ReleaseLifecycleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &lifecycle)...)
	if resp.Diagnostics.HasError() {
		return
	}

	templateID, err := t.createLifecycleTemplate(ctx, lifecycle)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating lifecycle template",
			err.Error(),
		)
		return
	}

	// The scope is always sent: an unset proto enum is GLOBAL.
	toCreate := &pb.CreateReleaseLifecycleRequest{
		Name:                lifecycle.Name.ValueString(),
		LifecycleTemplateId: templateID,
		Scope:               pb.ScopeType_ORGANIZATION,
	}
	if isKnownValue(lifecycle.ProjectID) {
		toCreate.Scope = pb.ScopeType_PROJECT
		toCreate.ProjectId = new(lifecycle.ProjectID.ValueString())
	} else {
		toCreate.OrgId = new(lifecycle.OrganizationID.ValueString())
	}

	created, err := t.client.ReleaseLifecyclesClient.CreateReleaseLifecycle(ctx, toCreate)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating release lifecycle",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := lifecycle.OrganizationID, lifecycle.ProjectID
	t.copyReleaseLifecycle(created, &lifecycle)
	// The API acted on the planned references, so the planned forms are kept.
	organizationGID, projectGID := releaseLifecycleScopeGIDs(created)
	lifecycle.OrganizationID = keepPlanned(plannedOrganizationID, organizationGID)
	lifecycle.ProjectID = keepPlanned(plannedProjectID, projectGID)
	resp.Diagnostics.Append(resp.State.Set(ctx, lifecycle)...)
}

func (t *releaseLifecycleResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state ReleaseLifecycleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.ReleaseLifecyclesClient.GetReleaseLifecycleByID(ctx,
		&pb.GetReleaseLifecycleByIdRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading release lifecycle",
			err.Error(),
		)
		return
	}

	// A lifecycle template's content cannot change, so the content is only downloaded after an
	// import or when the lifecycle was pointed at another template outside Terraform.
	if state.HCLData.IsNull() || state.LifecycleTemplateID.ValueString() != found.LifecycleTemplateId {
		data, dErr := t.readData(ctx, found.LifecycleTemplateId)
		if dErr != nil {
			resp.Diagnostics.AddError(
				"Error reading lifecycle template content",
				dErr.Error(),
			)
			return
		}
		state.HCLData = types.StringValue(data)
	}

	t.copyReleaseLifecycle(found, &state)
	// The references are set here, not in copyReleaseLifecycle: Read keeps or refreshes the
	// stored form, Create and Update keep the planned value.
	parts := prnutil.MustParseAny(found.Metadata.Prn).PathParts()
	if found.ProjectId != nil {
		state.OrganizationID = types.StringNull()
		state.ProjectID = keepOrRefresh(state.ProjectID, found.GetProjectId(), prnutil.TypeProject.Build(parts[0], parts[1]))
	} else {
		state.ProjectID = types.StringNull()
		state.OrganizationID = keepOrRefresh(state.OrganizationID, found.OrgId, prnutil.TypeOrganization.Build(parts[0]))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *releaseLifecycleResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan, state ReleaseLifecycleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name and scope force replacement, so only the content can change here. A change of a
	// reference's form alone needs no API call.
	if plan.HCLData.Equal(state.HCLData) {
		plan.LifecycleTemplateID = state.LifecycleTemplateID
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}

	// Lifecycle templates cannot be changed: upload a new one and point the lifecycle at it.
	// The old one stays, because Phobos cannot delete a lifecycle template.
	templateID, err := t.createLifecycleTemplate(ctx, plan)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating lifecycle template",
			err.Error(),
		)
		return
	}

	updated, err := t.client.ReleaseLifecyclesClient.UpdateReleaseLifecycle(ctx,
		&pb.UpdateReleaseLifecycleRequest{
			Id:                  plan.ID.ValueString(),
			LifecycleTemplateId: templateID,
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating release lifecycle",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := plan.OrganizationID, plan.ProjectID
	t.copyReleaseLifecycle(updated, &plan)
	// The API acted on the planned references, so the planned forms are kept.
	organizationGID, projectGID := releaseLifecycleScopeGIDs(updated)
	plan.OrganizationID = keepPlanned(plannedOrganizationID, organizationGID)
	plan.ProjectID = keepPlanned(plannedProjectID, projectGID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *releaseLifecycleResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state ReleaseLifecycleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.ReleaseLifecyclesClient.DeleteReleaseLifecycle(ctx,
		&pb.DeleteReleaseLifecycleRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting release lifecycle",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *releaseLifecycleResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyReleaseLifecycle copies the contents of a release lifecycle returned by Phobos into a
// Terraform plan or state. organization_id, project_id and hcl_data are set by the callers.
func (t *releaseLifecycleResource) copyReleaseLifecycle(src *pb.ReleaseLifecycle, dest *ReleaseLifecycleModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.LifecycleTemplateID = types.StringValue(src.LifecycleTemplateId)
}

// releaseLifecycleScopeGIDs returns the Global ID of the organization of an organization
// release lifecycle, or of the project of a project one; the other is "". The API returns the
// organization of a project release lifecycle too, but organization_id is not set for one.
func releaseLifecycleScopeGIDs(src *pb.ReleaseLifecycle) (organizationGID, projectGID string) {
	if src.ProjectId != nil {
		return "", src.GetProjectId()
	}
	return src.OrgId, ""
}
