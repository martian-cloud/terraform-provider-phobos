package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"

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

// Variable keys follow the same rule as names (phobosNameRegex).

const (
	// projectVariableMaxValueLength is the longest value Phobos accepts, in bytes.
	projectVariableMaxValueLength = 5000

	// projectVariableScopeAll is the environment scope of a deployment variable that applies
	// to every environment.
	projectVariableScopeAll = "*"

	pipelineTypeDeployment = "DEPLOYMENT"
	pipelineTypeRunbook    = "RUNBOOK"
)

// ProjectVariableModel is the model for one project variable.
// Fields intentionally omitted: CreatedBy, and the variable's own Global ID, which changes on
// every value change (see the id attribute).
type ProjectVariableModel struct {
	ID               types.String `tfsdk:"id"`
	ProjectID        types.String `tfsdk:"project_id"`
	Key              types.String `tfsdk:"key"`
	Value            types.String `tfsdk:"value"`
	PipelineType     types.String `tfsdk:"pipeline_type"`
	EnvironmentScope types.String `tfsdk:"environment_scope"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*projectVariableResource)(nil)
	_ resource.ResourceWithConfigure      = (*projectVariableResource)(nil)
	_ resource.ResourceWithImportState    = (*projectVariableResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*projectVariableResource)(nil)
	_ resource.ResourceWithValidateConfig = (*projectVariableResource)(nil)
)

// NewProjectVariableResource is a helper function to simplify the provider implementation.
func NewProjectVariableResource() resource.Resource {
	return &projectVariableResource{}
}

type projectVariableResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *projectVariableResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_project_variable"
}

func (t *projectVariableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages one project variable."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the project variable: the project's ID, a `/`, then " +
					"`<pipeline_type>:<environment_scope>:<key>`.",
				Description: "String identifier of the project variable: the project's ID, a /, then " +
					"<pipeline_type>:<environment_scope>:<key>.",
				Computed: true,
				// The variable's own Global ID changes on every value change, so the ID is built
				// from what identifies the variable in its project, which never changes in place.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project the variable belongs to.",
				Description:         "The ID or PRN of the project the variable belongs to.",
				Required:            true,
				// ModifyPlan forces a replacement when project_id moves to a different project; a
				// switch between the project's ID and its PRN is an in-place update.
			},
			"key": schema.StringAttribute{
				MarkdownDescription: "The variable's key: lowercase letters, digits, `-` and `_`, at most 64 characters.",
				Description:         "The variable's key: lowercase letters, digits, - and _, at most 64 characters.",
				Required:            true,
				// The key identifies the variable in its project, so a change is a new variable.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"value": schema.StringAttribute{
				MarkdownDescription: "The variable's value, at most 5000 characters.",
				Description:         "The variable's value, at most 5000 characters.",
				Required:            true,
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"pipeline_type": schema.StringAttribute{
				MarkdownDescription: "The pipelines the variable is for: `DEPLOYMENT` or `RUNBOOK`.",
				Description:         "The pipelines the variable is for: DEPLOYMENT or RUNBOOK.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"environment_scope": schema.StringAttribute{
				MarkdownDescription: "For a `DEPLOYMENT` variable, the environment it applies to, or `*` for all " +
					"environments. Defaults to `*`. A `RUNBOOK` variable has no environment scope: leave it unset or `\"\"`.",
				Description: "For a DEPLOYMENT variable, the environment it applies to, or * for all " +
					"environments. Defaults to *. A RUNBOOK variable has no environment scope: leave it unset or \"\".",
				Optional: true,
				Computed: true,
				// The default depends on pipeline_type, so ModifyPlan sets it, and also forces the
				// replacement a change needs: a static RequiresReplace would see the value as unknown
				// before ModifyPlan runs and replace on every update.
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *projectVariableResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig checks at plan time the rules Phobos enforces on a variable at apply, so a
// replacement cannot delete the old variable and then fail to create the new one. Values
// unknown until apply are not checked.
func (t *projectVariableResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config ProjectVariableModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, e := range validateProjectVariable(config) {
		resp.Diagnostics.AddAttributeError(e.path, e.summary, e.detail)
	}
}

// attributeError is one ValidateConfig finding, kept apart from the diagnostics so the rules
// can be unit tested.
type attributeError struct {
	path    path.Path
	summary string
	detail  string
}

// validateProjectVariable returns the rule violations in a project variable configuration.
func validateProjectVariable(config ProjectVariableModel) []attributeError {
	var errs []attributeError
	if isKnownValue(config.Key) && !phobosNameRegex.MatchString(config.Key.ValueString()) {
		errs = append(errs, attributeError{path.Root("key"), "Invalid project variable key",
			fmt.Sprintf("%q is not a valid key. A key may contain only lowercase letters, digits, - and _, "+
				"cannot start or end with - or _, and is at most 64 characters.", config.Key.ValueString())})
	}
	if isKnownValue(config.Value) && len(config.Value.ValueString()) > projectVariableMaxValueLength {
		errs = append(errs, attributeError{path.Root("value"), "Project variable value too long",
			fmt.Sprintf("The value is %d characters long; Phobos accepts at most %d.",
				len(config.Value.ValueString()), projectVariableMaxValueLength)})
	}
	if !isKnownValue(config.PipelineType) {
		return errs
	}
	scope := config.EnvironmentScope
	switch config.PipelineType.ValueString() {
	case pipelineTypeDeployment:
		if !isKnownValue(scope) {
			break
		}
		if v := scope.ValueString(); v != projectVariableScopeAll && !phobosNameRegex.MatchString(v) {
			errs = append(errs, attributeError{path.Root("environment_scope"), "Invalid environment scope",
				fmt.Sprintf("%q is not a valid environment scope for a DEPLOYMENT variable. Use * for all "+
					"environments, or an environment name.", v)})
		}
	case pipelineTypeRunbook:
		if isKnownValue(scope) && scope.ValueString() != "" {
			errs = append(errs, attributeError{path.Root("environment_scope"), "Invalid environment scope",
				"A RUNBOOK variable has no environment scope. Remove environment_scope, or set it to \"\"."})
		}
	default:
		errs = append(errs, attributeError{path.Root("pipeline_type"), "Invalid pipeline type",
			fmt.Sprintf("%q is not a valid pipeline type. Use DEPLOYMENT or RUNBOOK.", config.PipelineType.ValueString())})
	}
	return errs
}

// defaultEnvironmentScope returns the environment scope Phobos needs when none is configured.
func defaultEnvironmentScope(pipelineType string) string {
	if pipelineType == pipelineTypeDeployment {
		return projectVariableScopeAll
	}
	return ""
}

// ModifyPlan plans the default environment scope, forces a replacement when the environment
// scope changes, and forces one when project_id moves to a different project. A switch between
// the project's ID and its PRN is an in-place update.
func (t *projectVariableResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	// Nothing to plan on destroy.
	if req.Plan.Raw.IsNull() {
		return
	}

	var configScope, plannedType types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("environment_scope"), &configScope)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("pipeline_type"), &plannedType)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plannedScope := configScope
	if configScope.IsNull() {
		plannedScope = types.StringUnknown()
		if isKnownValue(plannedType) {
			plannedScope = types.StringValue(defaultEnvironmentScope(plannedType.ValueString()))
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("environment_scope"), plannedScope)...)
	}

	if !req.State.Raw.IsNull() {
		var priorScope types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("environment_scope"), &priorScope)...)
		if !plannedScope.Equal(priorScope) {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("environment_scope"))
		}
	}

	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

// projectVariableLocks serializes the provider's variable writes per project, keyed by the
// project's Global ID.
//
// This is specific to Phobos; the Tharsis provider needs no such lock. Each Phobos variable
// write reads the project's latest variable set and inserts the next revision, with no
// optimistic lock. Two writes to one project at the same time, as Terraform makes for
// several variables of one project in parallel, collide on the revision and one fails with
// AlreadyExists. The lock only covers this process: another Terraform run, or the UI, writing
// at the same time can still collide.
var projectVariableLocks = struct {
	sync.Mutex
	byProject map[string]*sync.Mutex
}{byProject: map[string]*sync.Mutex{}}

// lockProjectVariables locks the variable writes of a project and returns the unlock function.
func lockProjectVariables(projectGID string) func() {
	projectVariableLocks.Lock()
	m, ok := projectVariableLocks.byProject[projectGID]
	if !ok {
		m = &sync.Mutex{}
		projectVariableLocks.byProject[projectGID] = m
	}
	projectVariableLocks.Unlock()
	m.Lock()
	return m.Unlock
}

func (t *projectVariableResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var variable ProjectVariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &variable)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectGID, err := referenceGID(ctx, t.client, variable.ProjectID.ValueString(), prnutil.TypeProject)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating project variable",
			err.Error(),
		)
		return
	}

	unlock := lockProjectVariables(projectGID)
	defer unlock()

	// Writes go through PatchProjectVariables only. UpdateProjectVariable fails after it has
	// committed whenever the variable gets a new ID, which every value change gives it.
	set, err := t.client.ProjectVariablesClient.PatchProjectVariables(ctx,
		&pb.PatchProjectVariablesRequest{
			ProjectId: projectGID,
			CreateVariables: []*pb.ProjectVariableInput{{
				Key:              variable.Key.ValueString(),
				Value:            variable.Value.ValueString(),
				EnvironmentScope: new(variable.EnvironmentScope.ValueString()),
				PipelineType:     toPBPipelineType(variable.PipelineType.ValueString()),
			}},
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating project variable",
			err.Error(),
		)
		return
	}

	// The patch returns the new revision of the set, which holds the created variable.
	created, err := findProjectVariableInSet(ctx, t.client, projectGID, set.Metadata.Id, variable.PipelineType.ValueString(),
		variable.EnvironmentScope.ValueString(), variable.Key.ValueString())
	if err == nil && created == nil {
		err = fmt.Errorf("variable %s was not found in the project's latest variable set", projectVariableFQN(
			variable.PipelineType.ValueString(), variable.EnvironmentScope.ValueString(), variable.Key.ValueString()))
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading created project variable",
			err.Error(),
		)
		return
	}

	plannedProjectID := variable.ProjectID
	t.copyProjectVariable(created, &variable)
	// The API acted on the planned reference, so the planned form is kept.
	variable.ProjectID = keepPlanned(plannedProjectID, created.ProjectId)
	resp.Diagnostics.Append(resp.State.Set(ctx, variable)...)
}

func (t *projectVariableResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state ProjectVariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// After an import only the ID is known, so the variable is always found by its ID.
	projectGID, pipelineType, scope, key, err := parseProjectVariableID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading project variable",
			err.Error(),
		)
		return
	}

	found, err := findProjectVariable(ctx, t.client, projectGID, pipelineType, scope, key)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading project variable",
			err.Error(),
		)
		return
	}
	if found == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	t.copyProjectVariable(found, &state)
	// project_id is set here, not in copyProjectVariable: Read keeps or refreshes the stored
	// form, Create and Update keep the planned value.
	state.ProjectID = keepOrRefresh(state.ProjectID, found.ProjectId,
		prnutil.TypeProject.Build(prnutil.MustParseAny(found.Metadata.Prn).ParentPath()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *projectVariableResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan ProjectVariableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only the value (and the stored form of project_id) changes in place: everything else in
	// the ID forces a replacement, so the ID still names this variable.
	projectGID, pipelineType, scope, key, err := parseProjectVariableID(plan.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating project variable",
			err.Error(),
		)
		return
	}

	unlock := lockProjectVariables(projectGID)
	defer unlock()

	// The variable's ID changes with every value change, so the current one is looked up in
	// the latest set, under the lock.
	current, err := findProjectVariable(ctx, t.client, projectGID, pipelineType, scope, key)
	if err == nil && current == nil {
		err = fmt.Errorf("variable %s no longer exists in the project", projectVariableFQN(pipelineType, scope, key))
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating project variable",
			err.Error(),
		)
		return
	}

	updated := current
	if current.Value != plan.Value.ValueString() {
		set, pErr := t.client.ProjectVariablesClient.PatchProjectVariables(ctx,
			&pb.PatchProjectVariablesRequest{
				ProjectId: projectGID,
				ReplaceVariables: []*pb.ProjectVariableReplaceInput{{
					Id:               current.Metadata.Id,
					Key:              key,
					Value:            plan.Value.ValueString(),
					EnvironmentScope: new(scope),
					PipelineType:     toPBPipelineType(pipelineType),
				}},
			})
		if pErr != nil {
			resp.Diagnostics.AddError(
				"Error updating project variable",
				pErr.Error(),
			)
			return
		}

		updated, err = findProjectVariableInSet(ctx, t.client, projectGID, set.Metadata.Id, pipelineType, scope, key)
		if err == nil && updated == nil {
			err = fmt.Errorf("variable %s was not found in the project's latest variable set",
				projectVariableFQN(pipelineType, scope, key))
		}
		if err != nil {
			resp.Diagnostics.AddError(
				"Error reading updated project variable",
				err.Error(),
			)
			return
		}
	}

	plannedProjectID := plan.ProjectID
	t.copyProjectVariable(updated, &plan)
	// The API acted on the planned reference, so the planned form is kept.
	plan.ProjectID = keepPlanned(plannedProjectID, updated.ProjectId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *projectVariableResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state ProjectVariableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectGID, pipelineType, scope, key, err := parseProjectVariableID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error deleting project variable",
			err.Error(),
		)
		return
	}

	unlock := lockProjectVariables(projectGID)
	defer unlock()

	current, err := findProjectVariable(ctx, t.client, projectGID, pipelineType, scope, key)
	if err == nil && current != nil {
		// Deleting a variable writes a new revision of the set without it.
		_, err = t.client.ProjectVariablesClient.PatchProjectVariables(ctx,
			&pb.PatchProjectVariablesRequest{
				ProjectId:         projectGID,
				RemoveVariableIds: []string{current.Metadata.Id},
			})
	}
	if err != nil {
		// Handle the case that the project no longer exists.
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting project variable",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface. The ID is
// "<project_id>/<pipeline_type>:<environment_scope>:<key>", with the project's Global ID.
func (t *projectVariableResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	if _, _, _, _, err := parseProjectVariableID(req.ID); err != nil {
		resp.Diagnostics.AddError(
			"Error importing project variable",
			err.Error(),
		)
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyProjectVariable copies the contents of a project variable returned by Phobos into a
// Terraform plan or state. project_id is set by the callers.
func (t *projectVariableResource) copyProjectVariable(src *pb.ProjectVariable, dest *ProjectVariableModel) {
	pipelineType := src.PipelineType.String()
	dest.ID = types.StringValue(projectVariableID(src.ProjectId, pipelineType, src.EnvironmentScope, src.Key))
	dest.Key = types.StringValue(src.Key)
	dest.Value = types.StringValue(src.Value)
	dest.PipelineType = types.StringValue(pipelineType)
	dest.EnvironmentScope = types.StringValue(src.EnvironmentScope)
}

// projectVariableFQN returns the name that identifies a variable in its project, as Phobos
// builds it.
func projectVariableFQN(pipelineType, scope, key string) string {
	return pipelineType + ":" + scope + ":" + key
}

// projectVariableID returns the resource ID of a variable.
func projectVariableID(projectGID, pipelineType, scope, key string) string {
	return projectGID + "/" + projectVariableFQN(pipelineType, scope, key)
}

// parseProjectVariableID splits a resource ID "<project_id>/<pipeline_type>:<environment_scope>:<key>"
// on its first "/". The project half must be a Global ID: a project PRN contains "/" itself,
// so it could not be told apart from the rest. The second half is split on ":", which
// neither an environment scope nor a key may contain.
func parseProjectVariableID(id string) (projectGID, pipelineType, scope, key string, err error) {
	projectGID, fqn, ok := strings.Cut(id, "/")
	if !ok || projectGID == "" || fqn == "" {
		return "", "", "", "", fmt.Errorf(
			"expected an ID of the form <project_id>/<pipeline_type>:<environment_scope>:<key>, got %q", id)
	}
	if prnutil.IsPRN(projectGID) {
		return "", "", "", "", fmt.Errorf(
			"a project PRN cannot be used in the ID %q because it contains forward slashes; use the project's ID", id)
	}
	parts := strings.SplitN(fqn, ":", 3)
	if len(parts) != 3 || parts[2] == "" {
		return "", "", "", "", fmt.Errorf(
			"expected %q to be of the form <pipeline_type>:<environment_scope>:<key>", fqn)
	}
	if parts[0] != pipelineTypeDeployment && parts[0] != pipelineTypeRunbook {
		return "", "", "", "", fmt.Errorf("%q is not a valid pipeline type: use DEPLOYMENT or RUNBOOK", parts[0])
	}
	return projectGID, parts[0], parts[1], parts[2], nil
}

// toPBPipelineType converts a pipeline type name. It is always sent explicitly: the proto's
// zero value is RELEASE_LIFECYCLE, which Phobos rejects for a variable.
func toPBPipelineType(v string) pb.PipelineType {
	return pb.PipelineType(pb.PipelineType_value[v])
}

// findProjectVariable returns the variable with the given name in the project's latest
// variable set, or nil if there is none. Only the latest set is searched: older revisions
// keep every variable that ever existed.
func findProjectVariable(ctx context.Context, c *client.Client,
	projectGID, pipelineType, scope, key string,
) (*pb.ProjectVariable, error) {
	sets, err := c.ProjectVariablesClient.GetProjectVariableSets(ctx, &pb.GetProjectVariableSetsRequest{
		ProjectId: projectGID,
		Latest:    new(true),
	})
	if err != nil {
		return nil, err
	}
	if len(sets.VariableSets) == 0 {
		return nil, nil
	}
	return findProjectVariableInSet(ctx, c, projectGID, sets.VariableSets[0].Metadata.Id, pipelineType, scope, key)
}

// findProjectVariableInSet returns the variable with the given name in a variable set of the
// project, or nil if there is none.
func findProjectVariableInSet(ctx context.Context, c *client.Client,
	projectGID, setID, pipelineType, scope, key string,
) (*pb.ProjectVariable, error) {
	pbType := toPBPipelineType(pipelineType)
	request := &pb.GetProjectVariablesRequest{
		// Phobos needs the project even with a set ID: it authorizes on it.
		ProjectId:         new(projectGID),
		VariableSetId:     new(setID),
		PipelineType:      &pbType,
		EnvironmentScopes: []string{scope},
		// The search is a substring match, so the results are filtered for the exact key.
		Search:            new(key),
		PaginationOptions: &pb.PaginationOptions{First: new(int32(100))},
	}
	for {
		page, err := c.ProjectVariablesClient.GetProjectVariables(ctx, request)
		if err != nil {
			return nil, err
		}
		for _, v := range page.Variables {
			if v.Key == key && v.EnvironmentScope == scope && v.PipelineType == pbType {
				return v, nil
			}
		}
		if page.PageInfo == nil || !page.PageInfo.HasNextPage || page.PageInfo.EndCursor == nil {
			return nil, nil
		}
		request.PaginationOptions.After = page.PageInfo.EndCursor
	}
}
