package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/Masterminds/semver/v3"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/eval"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/validate"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// pipelineTemplateUploadedStatus is the status Phobos gives a pipeline template once its
// HCL has been uploaded.
const pipelineTemplateUploadedStatus = "uploaded"

// defaultVisibility is the visibility Phobos gives a pipeline template created without one.
const defaultVisibility = "PROJECT"

// maxPipelineTemplateLabels is the most labels Phobos accepts on a pipeline template
// (phobos-api internal/models/models.go).
const maxPipelineTemplateLabels = 10

// labelValueRegex is the rule Phobos applies to a label value (phobos-api
// internal/models/models.go). A label key follows phobosNameRegex.
var labelValueRegex = regexp.MustCompile(`^[a-zA-Z0-9\-_ ]{1,255}$`)

// uploadChunkSize is the size of each chunk streamed to an upload RPC, as the Phobos CLI uses.
const uploadChunkSize = 1024 * 1024

// PipelineTemplateModel is the model for a versioned pipeline template.
// Fields intentionally omitted: CreatedBy, Versioned (always true), Status and Error (Create
// fails unless the upload succeeded), Latest and Archived (change when other versions do).
type PipelineTemplateModel struct {
	ID              types.String `tfsdk:"id"`
	ProjectID       types.String `tfsdk:"project_id"`
	Name            types.String `tfsdk:"name"`
	SemanticVersion types.String `tfsdk:"semantic_version"`
	HCLData         types.String `tfsdk:"hcl_data"`
	Visibility      types.String `tfsdk:"visibility"`
	Labels          types.Map    `tfsdk:"labels"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*pipelineTemplateResource)(nil)
	_ resource.ResourceWithConfigure      = (*pipelineTemplateResource)(nil)
	_ resource.ResourceWithImportState    = (*pipelineTemplateResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*pipelineTemplateResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pipelineTemplateResource)(nil)
)

// NewPipelineTemplateResource is a helper function to simplify the provider implementation.
func NewPipelineTemplateResource() resource.Resource {
	return &pipelineTemplateResource{}
}

type pipelineTemplateResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *pipelineTemplateResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_pipeline_template"
}

func (t *pipelineTemplateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a version of a pipeline template."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the pipeline template.",
				Description:         "String identifier of the pipeline template.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project the pipeline template belongs to.",
				Description:         "The ID or PRN of the project the pipeline template belongs to.",
				Required:            true,
				// The API has no update for the project. ModifyPlan forces a replacement when
				// project_id moves to a different project; a switch between the project's ID and
				// its PRN is an in-place update that only changes the stored form.
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the pipeline template.",
				Description:         "The name of the pipeline template.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"semantic_version": schema.StringAttribute{
				MarkdownDescription: "The semantic version of the pipeline template, for example 1.0.0.",
				Description:         "The semantic version of the pipeline template, for example 1.0.0.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"hcl_data": schema.StringAttribute{
				MarkdownDescription: "The HCL content of the pipeline template. A change needs a new semantic_version.",
				Description:         "The HCL content of the pipeline template. A change needs a new semantic_version.",
				Required:            true,
				// An uploaded template cannot be changed.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"visibility": schema.StringAttribute{
				MarkdownDescription: "Who can use the pipeline template: PROJECT, ORGANIZATION or GLOBAL. " +
					"Defaults to PROJECT.",
				Description: "Who can use the pipeline template: PROJECT, ORGANIZATION or GLOBAL. " +
					"Defaults to PROJECT.",
				Optional: true,
				Computed: true,
				// Removing the visibility from the configuration plans the default, so the update resets it.
				Default: stringdefault.StaticString(defaultVisibility),
				Validators: []validator.String{
					stringvalidator.OneOf(pb.Visibility_PROJECT.String(), pb.Visibility_ORGANIZATION.String(),
						pb.Visibility_GLOBAL.String()),
				},
			},
			"labels": schema.MapAttribute{
				MarkdownDescription: "Labels of the pipeline template.",
				Description:         "Labels of the pipeline template.",
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				// Removing the labels from the configuration plans an empty map, so the update clears them.
				Default: mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(maxPipelineTemplateLabels),
					mapvalidator.KeysAre(stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage)),
					mapvalidator.ValueStringsAre(stringvalidator.RegexMatches(labelValueRegex,
						"must contain only letters, digits, -, _ and spaces, and be 1 to 255 characters long")),
				},
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *pipelineTemplateResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when project_id moves to a different object, and
// rejects a content change that keeps the same name and semantic version.
func (t *pipelineTemplateResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)

	// Only relevant on update: no prior state on create, nothing to do on destroy.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var state, plan PipelineTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if isContentChangeWithoutNewVersion(state, plan) {
		resp.Diagnostics.AddAttributeError(path.Root("semantic_version"), "Pipeline template content changed",
			"hcl_data changed but semantic_version did not. A pipeline template version cannot be changed "+
				"after upload: set a new semantic_version for the new content.")
	}
}

// isContentChangeWithoutNewVersion reports whether a known content change keeps the same name and
// semantic version. Replacing it would publish different content under a version already in use.
// A change of project is not checked: it is a different template either way.
func isContentChangeWithoutNewVersion(state, plan PipelineTemplateModel) bool {
	return isKnownValue(state.HCLData) && isKnownValue(plan.HCLData) &&
		!state.HCLData.Equal(plan.HCLData) &&
		state.Name.Equal(plan.Name) && state.SemanticVersion.Equal(plan.SemanticVersion)
}

// checkStrictSemver accepts only a full semantic version. Phobos parses the version leniently
// and stores it normalized, so "1.0" would be stored as "1.0.0" and show as a change on every plan.
func checkStrictSemver(v string) error {
	if _, err := semver.StrictNewVersion(v); err != nil {
		return fmt.Errorf("%q is not a semantic version such as 1.0.0: %w", v, err)
	}
	return nil
}

// decodePipelineTemplate decodes the HCL of a pipeline template, as "phobos pipeline validate"
// does before its plugin checks. Variables without a value are unknown, not an error.
func decodePipelineTemplate(data string) error {
	_, _, err := config.NewPipelineTemplate(bytes.NewReader([]byte(data)), validationContextBuilder)
	return err
}

// validationContextBuilder builds the evaluation context the Phobos CLI uses to validate a
// template offline: no variable values, and variables left unknown.
func validationContextBuilder(variableBlocks map[string]hcl.Body) (eval.ContextBuilder, error) {
	return eval.NewContextBuilder(validate.NewValidationContextData(nil), variableBlocks, eval.WithUnknownVars())
}

// upload streams the HCL to a created pipeline template and reads it back. Phobos reports
// an upload of HCL it cannot parse as a success and records the problem in the template's
// error field, so that field is checked.
func (t *pipelineTemplateResource) upload(ctx context.Context, id, data string) (*pb.PipelineTemplate, error) {
	stream, err := t.client.PipelineTemplatesClient.UploadPipelineTemplate(ctx)
	if err != nil {
		return nil, err
	}
	if err = stream.Send(&pb.UploadPipelineTemplateRequest{
		Data: &pb.UploadPipelineTemplateRequest_Info{Info: &pb.UploadPipelineTemplateMetadata{Id: id}},
	}); err != nil {
		return nil, err
	}
	if err = sendInChunks([]byte(data), func(chunk []byte) error {
		return stream.Send(&pb.UploadPipelineTemplateRequest{
			Data: &pb.UploadPipelineTemplateRequest_ChunkData{ChunkData: chunk},
		})
	}); err != nil {
		return nil, err
	}
	if _, err = stream.CloseAndRecv(); err != nil {
		return nil, err
	}

	uploaded, err := t.client.PipelineTemplatesClient.GetPipelineTemplateByID(ctx,
		&pb.GetPipelineTemplateByIdRequest{Id: id})
	if err != nil {
		return nil, err
	}
	if uploaded.Error != "" {
		return nil, fmt.Errorf("phobos rejected the pipeline template: %s", uploaded.Error)
	}
	if uploaded.Status != pipelineTemplateUploadedStatus {
		return nil, fmt.Errorf("pipeline template status is %q after the upload, expected %q",
			uploaded.Status, pipelineTemplateUploadedStatus)
	}
	return uploaded, nil
}

// sendInChunks passes data to send in chunks of uploadChunkSize, as the Phobos CLI streams uploads.
// A send error that is io.EOF means the server closed the stream; the real error comes from
// CloseAndRecv, so sending stops without an error.
func sendInChunks(data []byte, send func(chunk []byte) error) error {
	for start := 0; start < len(data); start += uploadChunkSize {
		end := min(start+uploadChunkSize, len(data))
		if err := send(data[start:end]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
	return nil
}

// readData downloads the HCL content of a pipeline template.
func (t *pipelineTemplateResource) readData(ctx context.Context, id string) (string, error) {
	stream, err := t.client.PipelineTemplatesClient.GetPipelineTemplateData(ctx,
		&pb.GetPipelineTemplateDataRequest{Id: id})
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

// ValidateConfig rejects at plan time what Phobos would refuse at apply: a semantic version it
// does not accept, and HCL that does not decode. The HCL is
// decoded as "phobos pipeline validate" decodes it, without the plugin checks, which need the
// server. Otherwise a replacement would delete the old version before the create fails. A
// value unknown until apply is not checked.
func (t *pipelineTemplateResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var cfg PipelineTemplateModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if isKnownValue(cfg.SemanticVersion) {
		if err := checkStrictSemver(cfg.SemanticVersion.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("semantic_version"), "Invalid semantic version", err.Error())
		}
	}
	if isKnownValue(cfg.HCLData) {
		if err := decodePipelineTemplate(cfg.HCLData.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("hcl_data"), "Invalid pipeline template", err.Error())
		}
	}
}

func (t *pipelineTemplateResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var template PipelineTemplateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &template)...)
	if resp.Diagnostics.HasError() {
		return
	}

	labels := map[string]string{}
	resp.Diagnostics.Append(template.Labels.ElementsAs(ctx, &labels, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Visibility is always sent: an unset proto enum is GLOBAL.
	created, err := t.client.PipelineTemplatesClient.CreatePipelineTemplate(ctx,
		&pb.CreatePipelineTemplateRequest{
			ProjId:          template.ProjectID.ValueString(),
			Versioned:       true,
			Name:            new(template.Name.ValueString()),
			SemanticVersion: new(template.SemanticVersion.ValueString()),
			Visibility:      new(pb.Visibility(pb.Visibility_value[template.Visibility.ValueString()])),
			Labels:          labels,
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating pipeline template",
			err.Error(),
		)
		return
	}

	uploaded, err := t.upload(ctx, created.Metadata.Id, template.HCLData.ValueString())
	if err != nil {
		// The template exists but is unusable. Delete it, so a corrected apply can create the
		// same version again.
		if _, dErr := t.client.PipelineTemplatesClient.DeletePipelineTemplate(ctx,
			&pb.DeletePipelineTemplateRequest{Id: created.Metadata.Id}); dErr != nil {
			err = errors.Join(err, fmt.Errorf("deleting the failed pipeline template %s: %w", created.Metadata.Id, dErr))
		}
		resp.Diagnostics.AddError(
			"Error uploading pipeline template",
			err.Error(),
		)
		return
	}

	plannedProjectID := template.ProjectID
	t.copyPipelineTemplate(uploaded, &template)
	// The API acted on the planned reference, so the planned form is kept.
	template.ProjectID = keepPlanned(plannedProjectID, uploaded.ProjId)
	resp.Diagnostics.Append(resp.State.Set(ctx, template)...)
}

func (t *pipelineTemplateResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state PipelineTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.PipelineTemplatesClient.GetPipelineTemplateByID(ctx,
		&pb.GetPipelineTemplateByIdRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading pipeline template",
			err.Error(),
		)
		return
	}

	// An uploaded template's content cannot change, so it is only downloaded when the state has
	// none, after an import.
	if state.HCLData.IsNull() {
		data, dErr := t.readData(ctx, found.Metadata.Id)
		if dErr != nil {
			resp.Diagnostics.AddError(
				"Error reading pipeline template content",
				dErr.Error(),
			)
			return
		}
		state.HCLData = types.StringValue(data)
	}

	t.copyPipelineTemplate(found, &state)
	// project_id is set here, not in copyPipelineTemplate: Read keeps or refreshes the stored
	// form, Create and Update keep the planned value.
	parts := prnutil.MustParseAny(found.Metadata.Prn).PathParts()
	state.ProjectID = keepOrRefresh(state.ProjectID, found.ProjId, prnutil.TypeProject.Build(parts[0], parts[1]))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *pipelineTemplateResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan PipelineTemplateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	labels := map[string]string{}
	resp.Diagnostics.Append(plan.Labels.ElementsAs(ctx, &labels, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only visibility and labels can change in place; every other attribute forces replacement.
	updated, err := t.client.PipelineTemplatesClient.UpdatePipelineTemplate(ctx,
		&pb.UpdatePipelineTemplateRequest{
			Id:           plan.ID.ValueString(),
			Visibility:   new(pb.Visibility(pb.Visibility_value[plan.Visibility.ValueString()])),
			UpdateLabels: new(true),
			Labels:       labels,
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating pipeline template",
			err.Error(),
		)
		return
	}

	plannedProjectID := plan.ProjectID
	t.copyPipelineTemplate(updated, &plan)
	// The API acted on the planned reference, so the planned form is kept.
	plan.ProjectID = keepPlanned(plannedProjectID, updated.ProjId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *pipelineTemplateResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state PipelineTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// No force: Phobos refuses to delete a version a pipeline or an enabled schedule uses.
	_, err := t.client.PipelineTemplatesClient.DeletePipelineTemplate(ctx,
		&pb.DeletePipelineTemplateRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting pipeline template",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *pipelineTemplateResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyPipelineTemplate copies the contents of a pipeline template returned by Phobos into a
// Terraform plan or state. project_id and hcl_data are set by the callers.
func (t *pipelineTemplateResource) copyPipelineTemplate(src *pb.PipelineTemplate, dest *PipelineTemplateModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.GetName())
	dest.SemanticVersion = types.StringValue(src.GetSemanticVersion())
	dest.Visibility = types.StringValue(src.Visibility)

	labels := make(map[string]attr.Value, len(src.Labels))
	for k, v := range src.Labels {
		labels[k] = types.StringValue(v)
	}
	dest.Labels = types.MapValueMust(types.StringType, labels)
}
