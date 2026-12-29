package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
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
	"google.golang.org/protobuf/types/known/timestamppb"
)

// minimumCronInterval is the shortest average interval between runs Phobos accepts for a
// cron schedule (pipeline_schedule.go).
const minimumCronInterval = 15 * time.Minute

// PipelineScheduleModel is the model for a pipeline schedule.
// Fields intentionally omitted: CreatedBy, ScheduleType (follows from cron_expression and
// scheduled_at), NextRunAt, LastPipelineID and LastError (change as the schedule runs).
type PipelineScheduleModel struct {
	ID                  types.String `tfsdk:"id"`
	ProjectID           types.String `tfsdk:"project_id"`
	Name                types.String `tfsdk:"name"`
	Description         types.String `tfsdk:"description"`
	PipelineTemplateID  types.String `tfsdk:"pipeline_template_id"`
	PipelineType        types.String `tfsdk:"pipeline_type"`
	EnvironmentName     types.String `tfsdk:"environment_name"`
	CronExpression      types.String `tfsdk:"cron_expression"`
	CronTimezone        types.String `tfsdk:"cron_timezone"`
	ScheduledAt         types.String `tfsdk:"scheduled_at"`
	VariableSetRevision types.String `tfsdk:"variable_set_revision"`
	Variables           types.Set    `tfsdk:"variables"`
	Enabled             types.Bool   `tfsdk:"enabled"`
	Status              types.String `tfsdk:"status"`
}

// PipelineScheduleVariableModel is one variable passed to the pipelines a schedule creates.
type PipelineScheduleVariableModel struct {
	Key      types.String `tfsdk:"key"`
	Value    types.String `tfsdk:"value"`
	Category types.String `tfsdk:"category"`
}

// pipelineScheduleVariableType is the Terraform type of one element of variables.
var pipelineScheduleVariableType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"key":      types.StringType,
	"value":    types.StringType,
	"category": types.StringType,
}}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*pipelineScheduleResource)(nil)
	_ resource.ResourceWithConfigure      = (*pipelineScheduleResource)(nil)
	_ resource.ResourceWithImportState    = (*pipelineScheduleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*pipelineScheduleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pipelineScheduleResource)(nil)
)

// NewPipelineScheduleResource is a helper function to simplify the provider implementation.
func NewPipelineScheduleResource() resource.Resource {
	return &pipelineScheduleResource{}
}

type pipelineScheduleResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *pipelineScheduleResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_pipeline_schedule"
}

func (t *pipelineScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a pipeline schedule."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the pipeline schedule.",
				Description:         "String identifier of the pipeline schedule.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project the pipeline schedule belongs to.",
				Description:         "The ID or PRN of the project the pipeline schedule belongs to.",
				Required:            true,
				// The API has no update for the project. ModifyPlan forces a replacement when
				// project_id moves to a different project; a switch between the project's ID and
				// its PRN is an in-place update that only changes the stored form.
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the pipeline schedule.",
				Description:         "The name of the pipeline schedule.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(phobosNameRegex, phobosNameRegexMessage),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the pipeline schedule, at most 100 characters.",
				Description:         "A description of the pipeline schedule, at most 100 characters.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.LengthAtMost(phobosMaxDescriptionLength),
				},
			},
			"pipeline_template_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the versioned pipeline template the scheduled pipelines run.",
				Description:         "The ID or PRN of the versioned pipeline template the scheduled pipelines run.",
				Required:            true,
				// Can be updated in place, so no replacement.
			},
			"pipeline_type": schema.StringAttribute{
				MarkdownDescription: "The type of the scheduled pipelines: RUNBOOK or DEPLOYMENT.",
				Description:         "The type of the scheduled pipelines: RUNBOOK or DEPLOYMENT.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.OneOf(pb.PipelineType_RUNBOOK.String(), pb.PipelineType_DEPLOYMENT.String()),
				},
			},
			"environment_name": schema.StringAttribute{
				MarkdownDescription: "The environment a DEPLOYMENT pipeline deploys to. Required for DEPLOYMENT, " +
					"not allowed for RUNBOOK.",
				Description: "The environment a DEPLOYMENT pipeline deploys to. Required for DEPLOYMENT, " +
					"not allowed for RUNBOOK.",
				Optional: true,
			},
			"cron_expression": schema.StringAttribute{
				MarkdownDescription: "The cron expression of a recurring schedule, with at least 15 minutes between runs " +
					"on average. Set exactly one of cron_expression and scheduled_at.",
				Description: "The cron expression of a recurring schedule, with at least 15 minutes between runs " +
					"on average. Set exactly one of cron_expression and scheduled_at.",
				Optional: true,
			},
			"cron_timezone": schema.StringAttribute{
				MarkdownDescription: "The IANA time zone of cron_expression, for example Europe/Warsaw. " +
					"Phobos uses UTC when it is not set or \"\". Not allowed with scheduled_at.",
				Description: "The IANA time zone of cron_expression, for example Europe/Warsaw. " +
					"Phobos uses UTC when it is not set or \"\". Not allowed with scheduled_at.",
				Optional: true,
			},
			"scheduled_at": schema.StringAttribute{
				MarkdownDescription: "The RFC 3339 date and time of a one-time schedule, for example " +
					"2030-01-01T09:00:00Z. Set exactly one of cron_expression and scheduled_at.",
				Description: "The RFC 3339 date and time of a one-time schedule, for example " +
					"2030-01-01T09:00:00Z. Set exactly one of cron_expression and scheduled_at.",
				Optional: true,
			},
			"variable_set_revision": schema.StringAttribute{
				MarkdownDescription: "The project variable set revision the scheduled pipelines use. " +
					"When it is not set, the pipelines are created without a project variable set.",
				Description: "The project variable set revision the scheduled pipelines use. " +
					"When it is not set, the pipelines are created without a project variable set.",
				Optional: true,
			},
			"variables": schema.SetNestedAttribute{
				MarkdownDescription: "Variables passed to the scheduled pipelines.",
				Description:         "Variables passed to the scheduled pipelines.",
				Optional:            true,
				Computed:            true,
				// Removing the variables from the configuration plans an empty set, so the update clears them.
				Default: setdefault.StaticValue(types.SetValueMust(pipelineScheduleVariableType, []attr.Value{})),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key": schema.StringAttribute{
							MarkdownDescription: "The name of the variable.",
							Description:         "The name of the variable.",
							Required:            true,
						},
						"value": schema.StringAttribute{
							MarkdownDescription: "The value of the variable.",
							Description:         "The value of the variable.",
							Required:            true,
						},
						"category": schema.StringAttribute{
							MarkdownDescription: "Whether the variable is an HCL variable of the pipeline template (HCL) " +
								"or an environment variable of the pipeline (ENVIRONMENT).",
							Description: "Whether the variable is an HCL variable of the pipeline template (HCL) " +
								"or an environment variable of the pipeline (ENVIRONMENT).",
							Required: true,
							Validators: []validator.String{
								stringvalidator.OneOf(pb.PipelineScheduleVariableCategory_HCL.String(), pb.PipelineScheduleVariableCategory_ENVIRONMENT.String()),
							},
						},
					},
				},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the schedule creates pipelines. Defaults to true.",
				Description:         "Whether the schedule creates pipelines. Defaults to true.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "SCHEDULED, or COMPLETED once a one-time schedule has run. " +
					"Phobos refuses any change to a completed schedule.",
				Description: "SCHEDULED, or COMPLETED once a one-time schedule has run. " +
					"Phobos refuses any change to a completed schedule.",
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *pipelineScheduleResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when project_id moves to a different object.
func (t *pipelineScheduleResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

// validatePipelineSchedule applies the rules of Phobos's pipeline schedule model that span
// several attributes, or need the time. now is the time the cron interval is measured from.
// The enums are checked by their attribute validators.
func validatePipelineSchedule(cfg PipelineScheduleModel, now time.Time, diags *diag.Diagnostics) {
	// The environment is required for a deployment and not allowed for a runbook.
	if isKnownValue(cfg.PipelineType) && !cfg.EnvironmentName.IsUnknown() {
		switch cfg.PipelineType.ValueString() {
		case pb.PipelineType_DEPLOYMENT.String():
			if cfg.EnvironmentName.ValueString() == "" {
				diags.AddAttributeError(path.Root("environment_name"), "Missing environment name",
					"A DEPLOYMENT schedule needs environment_name.")
			}
		case pb.PipelineType_RUNBOOK.String():
			if !cfg.EnvironmentName.IsNull() {
				diags.AddAttributeError(path.Root("environment_name"), "Unexpected environment name",
					"A RUNBOOK schedule must not set environment_name.")
			}
		}
	}

	// Exactly one schedule type.
	if !cfg.CronExpression.IsUnknown() && !cfg.ScheduledAt.IsUnknown() &&
		cfg.CronExpression.IsNull() == cfg.ScheduledAt.IsNull() {
		diags.AddAttributeError(path.Root("cron_expression"), "Invalid schedule",
			"Set exactly one of cron_expression (a recurring schedule) and scheduled_at (a one-time schedule).")
	}
	// Phobos takes "" as no time zone. It accepts a time zone on a one-time schedule at create,
	// but clears it on every update, so the provider could never keep it.
	if isKnownValue(cfg.CronTimezone) && cfg.CronTimezone.ValueString() != "" && cfg.CronExpression.IsNull() {
		diags.AddAttributeError(path.Root("cron_timezone"), "Unexpected cron time zone",
			"cron_timezone applies only to a schedule with cron_expression.")
	}
	if isKnownValue(cfg.CronExpression) {
		if err := checkCronExpression(cfg.CronExpression.ValueString(), now); err != nil {
			diags.AddAttributeError(path.Root("cron_expression"), "Invalid cron expression", err.Error())
		}
	}
	if isKnownValue(cfg.CronTimezone) {
		if _, err := time.LoadLocation(cfg.CronTimezone.ValueString()); err != nil {
			diags.AddAttributeError(path.Root("cron_timezone"), "Invalid cron time zone",
				fmt.Sprintf("%q is not an IANA time zone such as Europe/Warsaw.", cfg.CronTimezone.ValueString()))
		}
	}
	if isKnownValue(cfg.ScheduledAt) {
		if _, err := time.Parse(time.RFC3339, cfg.ScheduledAt.ValueString()); err != nil {
			diags.AddAttributeError(path.Root("scheduled_at"), "Invalid scheduled_at",
				fmt.Sprintf("%q is not an RFC 3339 date and time such as 2030-01-01T09:00:00Z.", cfg.ScheduledAt.ValueString()))
		}
	}
}

// checkCronExpression applies Phobos's cron rules: the expression parses, and its runs over
// the next day are at least minimumCronInterval apart on average.
func checkCronExpression(expression string, now time.Time) error {
	exp, err := cronexpr.Parse(expression)
	if err != nil {
		return err
	}
	first := exp.Next(now.UTC())
	current := first
	var count int
	for count < 10 {
		next := exp.Next(current)
		if next.Sub(first) > 24*time.Hour {
			break
		}
		current = next
		count++
	}
	if count > 0 && current.Sub(first)/time.Duration(count) < minimumCronInterval {
		return fmt.Errorf("%q runs more often than every %s on average", expression, minimumCronInterval)
	}
	return nil
}

// keepEnabledIfCompleted returns the enabled value to store after a read: the API's, unless the
// schedule has completed, which disables it, and a known value is stored.
func keepEnabledIfCompleted(stored types.Bool, found *pb.PipelineSchedule) types.Bool {
	if found.Status == pb.PipelineScheduleStatus_COMPLETED && !stored.IsNull() && !stored.IsUnknown() {
		return stored
	}
	return types.BoolValue(found.Enabled)
}

// keepOrRefreshTime returns the scheduled_at value to store after a read. The stored text is
// kept while it names the same second as the API's time, so a configured offset such as
// +01:00 is not rewritten to UTC. Phobos keeps whole seconds only.
func keepOrRefreshTime(stored types.String, api *timestamppb.Timestamp) types.String {
	if api == nil {
		return types.StringNull()
	}
	apiTime := api.AsTime().Truncate(time.Second)
	if isKnownValue(stored) {
		if t, err := time.Parse(time.RFC3339, stored.ValueString()); err == nil && t.Truncate(time.Second).Equal(apiTime) {
			return stored
		}
	}
	return types.StringValue(apiTime.UTC().Format(time.RFC3339))
}

// ValidateConfig rejects at plan time what Phobos would refuse at apply, with the rules of its
// pipeline schedule model. Otherwise a replacement would delete the old schedule before the
// create fails. A value unknown until apply is not checked.
func (t *pipelineScheduleResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var cfg PipelineScheduleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validatePipelineSchedule(cfg, time.Now(), &resp.Diagnostics)
}

func (t *pipelineScheduleResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var schedule PipelineScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &schedule)...)
	if resp.Diagnostics.HasError() {
		return
	}

	variables, diags := toPBScheduleVariables(ctx, schedule.Variables)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The enums are always sent: their proto zero values are RELEASE_LIFECYCLE and CRON.
	toCreate := &pb.CreatePipelineScheduleRequest{
		ProjectId:           schedule.ProjectID.ValueString(),
		Name:                schedule.Name.ValueString(),
		Description:         schedule.Description.ValueString(),
		PipelineTemplateId:  schedule.PipelineTemplateID.ValueString(),
		PipelineType:        pb.PipelineType(pb.PipelineType_value[schedule.PipelineType.ValueString()]),
		EnvironmentName:     schedule.EnvironmentName.ValueStringPointer(),
		ScheduleType:        pb.PipelineScheduleType_CRON,
		CronExpression:      schedule.CronExpression.ValueStringPointer(),
		CronTimezone:        schedule.CronTimezone.ValueStringPointer(),
		VariableSetRevision: schedule.VariableSetRevision.ValueStringPointer(),
		Variables:           variables,
	}
	if !schedule.ScheduledAt.IsNull() {
		toCreate.ScheduleType = pb.PipelineScheduleType_DATETIME
		toCreate.ScheduledAt, diags = toTimestamp(schedule.ScheduledAt)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	created, err := t.client.PipelineSchedulesClient.CreatePipelineSchedule(ctx, toCreate)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating pipeline schedule",
			err.Error(),
		)
		return
	}

	// Phobos creates every schedule enabled, so a disabled one is disabled with an update.
	if !schedule.Enabled.ValueBool() {
		created, err = t.client.PipelineSchedulesClient.UpdatePipelineSchedule(ctx,
			&pb.UpdatePipelineScheduleRequest{
				Id:      created.Metadata.Id,
				Enabled: new(false),
			})
		if err != nil {
			// Delete the schedule just created, so an enabled schedule is not left behind
			// outside the state and a corrected apply can create it again.
			if _, dErr := t.client.PipelineSchedulesClient.DeletePipelineSchedule(ctx,
				&pb.DeletePipelineScheduleRequest{Id: created.Metadata.Id}); dErr != nil {
				err = errors.Join(err, fmt.Errorf("deleting the pipeline schedule %s: %w", created.Metadata.Id, dErr))
			}
			resp.Diagnostics.AddError(
				"Error disabling pipeline schedule",
				err.Error(),
			)
			return
		}
	}

	plannedProjectID, plannedPipelineTemplateID := schedule.ProjectID, schedule.PipelineTemplateID
	t.copyPipelineSchedule(created, &schedule)
	// The API acted on the planned values: the references, scheduled_at and the variables are
	// kept as planned.
	schedule.ProjectID = keepPlanned(plannedProjectID, created.ProjectId)
	schedule.PipelineTemplateID = keepPlanned(plannedPipelineTemplateID, created.GetPipelineTemplateId())
	resp.Diagnostics.Append(resp.State.Set(ctx, schedule)...)
}

func (t *pipelineScheduleResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state PipelineScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.PipelineSchedulesClient.GetPipelineScheduleByID(ctx,
		&pb.GetPipelineScheduleByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading pipeline schedule",
			err.Error(),
		)
		return
	}

	vars, err := t.client.PipelineSchedulesClient.GetPipelineScheduleVariables(ctx,
		&pb.GetPipelineScheduleVariablesRequest{
			PipelineScheduleId: found.Metadata.Id,
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading pipeline schedule variables",
			err.Error(),
		)
		return
	}

	priorEnabled := state.Enabled
	t.copyPipelineSchedule(found, &state)
	// Running a one-time schedule completes and disables it. That is not a change to report:
	// Phobos refuses any update of a completed schedule, so the stored value is kept.
	state.Enabled = keepEnabledIfCompleted(priorEnabled, found)

	var diags diag.Diagnostics
	state.Variables, diags = fromPBScheduleVariables(vars.Variables)
	resp.Diagnostics.Append(diags...)

	// The references and scheduled_at are set here, not in copyPipelineSchedule: Read keeps or
	// refreshes the stored form, Create and Update keep the planned value.
	parts := prnutil.MustParseAny(found.Metadata.Prn).PathParts()
	state.ProjectID = keepOrRefresh(state.ProjectID, found.ProjectId, prnutil.TypeProject.Build(parts[0], parts[1]))
	if found.PipelineTemplateId == nil {
		// The template was deleted, which leaves the schedule without one.
		state.PipelineTemplateID = types.StringNull()
	} else {
		state.PipelineTemplateID = keepOrRefreshResolve(ctx, t.client, state.PipelineTemplateID,
			found.GetPipelineTemplateId(), prnutil.TypePipelineTemplate)
	}
	state.ScheduledAt = keepOrRefreshTime(state.ScheduledAt, found.ScheduledAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *pipelineScheduleResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan PipelineScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	variables, diags := toPBScheduleVariables(ctx, plan.Variables)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Every updatable field is sent. "" clears an optional string; the variables wrapper with
	// an empty list clears the variables. Name and project_id force replacement.
	toUpdate := &pb.UpdatePipelineScheduleRequest{
		Id:                  plan.ID.ValueString(),
		Description:         new(plan.Description.ValueString()),
		PipelineTemplateId:  new(plan.PipelineTemplateID.ValueString()),
		PipelineType:        new(pb.PipelineType(pb.PipelineType_value[plan.PipelineType.ValueString()])),
		EnvironmentName:     new(plan.EnvironmentName.ValueString()),
		VariableSetRevision: new(plan.VariableSetRevision.ValueString()),
		Variables:           &pb.PipelineScheduleVariableList{Variables: variables},
		Enabled:             new(plan.Enabled.ValueBool()),
	}
	if plan.ScheduledAt.IsNull() {
		// Switching to CRON clears scheduled_at.
		toUpdate.ScheduleType = new(pb.PipelineScheduleType_CRON)
		toUpdate.CronExpression = new(plan.CronExpression.ValueString())
		toUpdate.CronTimezone = new(plan.CronTimezone.ValueString())
	} else {
		// Switching to DATETIME clears the cron fields.
		toUpdate.ScheduleType = new(pb.PipelineScheduleType_DATETIME)
		toUpdate.ScheduledAt, diags = toTimestamp(plan.ScheduledAt)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	updated, err := t.client.PipelineSchedulesClient.UpdatePipelineSchedule(ctx, toUpdate)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating pipeline schedule",
			err.Error(),
		)
		return
	}

	plannedProjectID, plannedPipelineTemplateID := plan.ProjectID, plan.PipelineTemplateID
	t.copyPipelineSchedule(updated, &plan)
	// The API acted on the planned values: the references, scheduled_at and the variables are
	// kept as planned.
	plan.ProjectID = keepPlanned(plannedProjectID, updated.ProjectId)
	plan.PipelineTemplateID = keepPlanned(plannedPipelineTemplateID, updated.GetPipelineTemplateId())
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *pipelineScheduleResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state PipelineScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.PipelineSchedulesClient.DeletePipelineSchedule(ctx,
		&pb.DeletePipelineScheduleRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting pipeline schedule",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *pipelineScheduleResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyPipelineSchedule copies the contents of a pipeline schedule returned by Phobos into a
// Terraform plan or state. project_id, pipeline_template_id, scheduled_at and variables are set
// by the callers.
func (t *pipelineScheduleResource) copyPipelineSchedule(src *pb.PipelineSchedule, dest *PipelineScheduleModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
	dest.PipelineType = types.StringValue(src.PipelineType.String())
	dest.EnvironmentName = types.StringPointerValue(src.EnvironmentName)
	dest.CronExpression = types.StringPointerValue(src.CronExpression)
	dest.CronTimezone = keepEmptyTimezone(dest.CronTimezone, src.CronTimezone)
	dest.VariableSetRevision = types.StringPointerValue(src.VariableSetRevision)
	dest.Enabled = types.BoolValue(src.Enabled)
	dest.Status = types.StringValue(src.Status.String())
}

// keepEmptyTimezone returns the cron time zone to store. Phobos takes "" as no time zone, and
// returns either "" or none for it, so a prior "" is kept while the API has no time zone.
func keepEmptyTimezone(prior types.String, api *string) types.String {
	if api == nil || *api == "" {
		if isKnownValue(prior) && prior.ValueString() == "" {
			return prior
		}
		return types.StringNull()
	}
	return types.StringValue(*api)
}

// toTimestamp converts a validated RFC 3339 string to a proto timestamp.
func toTimestamp(v types.String) (*timestamppb.Timestamp, diag.Diagnostics) {
	var diags diag.Diagnostics
	t, err := time.Parse(time.RFC3339, v.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("scheduled_at"), "Invalid scheduled_at", err.Error())
		return nil, diags
	}
	return timestamppb.New(t), diags
}

// toPBScheduleVariables converts the variables attribute to the proto list. It never returns
// nil, so an update with no variables clears them.
func toPBScheduleVariables(ctx context.Context, set types.Set) ([]*pb.PipelineScheduleVariable, diag.Diagnostics) {
	var variables []PipelineScheduleVariableModel
	diags := set.ElementsAs(ctx, &variables, false)
	out := make([]*pb.PipelineScheduleVariable, 0, len(variables))
	for _, v := range variables {
		out = append(out, &pb.PipelineScheduleVariable{
			Key:      v.Key.ValueString(),
			Value:    v.Value.ValueString(),
			Category: pb.PipelineScheduleVariableCategory(pb.PipelineScheduleVariableCategory_value[v.Category.ValueString()]),
		})
	}
	return out, diags
}

// fromPBScheduleVariables converts the API's variables to the variables attribute, an empty
// set when there are none.
func fromPBScheduleVariables(variables []*pb.PipelineScheduleVariable) (types.Set, diag.Diagnostics) {
	elements := make([]attr.Value, 0, len(variables))
	var diags diag.Diagnostics
	for _, v := range variables {
		obj, d := types.ObjectValue(pipelineScheduleVariableType.AttrTypes, map[string]attr.Value{
			"key":      types.StringValue(v.Key),
			"value":    types.StringValue(v.Value),
			"category": types.StringValue(v.Category.String()),
		})
		diags.Append(d...)
		elements = append(elements, obj)
	}
	set, d := types.SetValue(pipelineScheduleVariableType, elements)
	diags.Append(d...)
	return set, diags
}
