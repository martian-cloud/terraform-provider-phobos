package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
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

// AgentServiceAccountAssignmentModel is the model for an agent service-account assignment.
// The two input IDs are stored exactly as the caller supplied them (a PRN or a Global ID);
// they are resolved to Global IDs only transiently for the API calls, so the state value of a
// Required attribute never changes during apply.
type AgentServiceAccountAssignmentModel struct {
	ID               types.String `tfsdk:"id"`
	AgentID          types.String `tfsdk:"agent_id"`
	ServiceAccountID types.String `tfsdk:"service_account_id"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*agentServiceAccountAssignmentResource)(nil)
	_ resource.ResourceWithConfigure      = (*agentServiceAccountAssignmentResource)(nil)
	_ resource.ResourceWithImportState    = (*agentServiceAccountAssignmentResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*agentServiceAccountAssignmentResource)(nil)
	_ resource.ResourceWithValidateConfig = (*agentServiceAccountAssignmentResource)(nil)
)

// NewAgentServiceAccountAssignmentResource is a helper function to simplify the provider implementation.
func NewAgentServiceAccountAssignmentResource() resource.Resource {
	return &agentServiceAccountAssignmentResource{}
}

type agentServiceAccountAssignmentResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *agentServiceAccountAssignmentResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_agent_service_account_assignment"
}

func (t *agentServiceAccountAssignmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Assigns a service account to an agent, letting the agent authenticate as it."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "An ID for this phobos_agent_service_account_assignment resource.",
				Description:         "An ID for this phobos_agent_service_account_assignment resource.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(), // set once during create, kept in state thereafter
				},
			},
			"agent_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the agent.",
				Description:         "The ID or PRN of the agent.",
				Required:            true,
			},
			"service_account_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the service account to assign. It must be an organization service account of the agent's organization.",
				Description:         "The ID or PRN of the service account to assign. It must be an organization service account of the agent's organization.",
				Required:            true,
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *agentServiceAccountAssignmentResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig rejects at plan time an assignment Phobos refuses at apply, when both inputs are
// PRNs and so name their organizations: an organization agent takes only an organization service
// account of its own organization, and a shared agent only a global one. Global IDs, and values
// unknown until apply, are left to the API.
func (t *agentServiceAccountAssignmentResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config AgentServiceAccountAssignmentModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !isKnownValue(config.AgentID) || !isKnownValue(config.ServiceAccountID) {
		return
	}
	if problem := agentServiceAccountScopeProblem(config.AgentID.ValueString(), config.ServiceAccountID.ValueString()); problem != "" {
		resp.Diagnostics.AddAttributeError(path.Root("service_account_id"), "Service account cannot be assigned to the agent", problem)
	}
}

// agentServiceAccountScopeProblem returns why Phobos would refuse to assign the service account
// to the agent, or "" when it cannot tell or sees no problem. It only judges two PRNs:
// prn:agent:<org>/<name> (an organization agent) or prn:agent:<name> (a shared agent), and
// prn:service_account:[<org>[/<project>]/]<name>.
func agentServiceAccountScopeProblem(agentRef, serviceAccountRef string) string {
	if !prnutil.IsPRN(agentRef) || !prnutil.IsPRN(serviceAccountRef) {
		return ""
	}
	agent, err := prnutil.TypeAgent.Parse(agentRef)
	if err != nil {
		return ""
	}
	serviceAccount, err := prnutil.TypeServiceAccount.Parse(serviceAccountRef)
	if err != nil {
		return ""
	}
	agentParts, serviceAccountParts := agent.PathParts(), serviceAccount.PathParts()

	if len(agentParts) == 1 {
		if len(serviceAccountParts) != 1 {
			return fmt.Sprintf("%s is a shared agent, which takes only a global service account.", agentRef)
		}
		return ""
	}
	switch len(serviceAccountParts) {
	case 1:
		return fmt.Sprintf("%s is a global service account, which cannot be assigned to an organization agent.", serviceAccountRef)
	case 3:
		return fmt.Sprintf("%s is a project service account, which cannot be assigned to an organization agent.", serviceAccountRef)
	}
	if serviceAccountParts[0] != agentParts[0] {
		return fmt.Sprintf("%s belongs to organization %q, but the agent %s belongs to organization %q.",
			serviceAccountRef, serviceAccountParts[0], agentRef, agentParts[0])
	}
	return ""
}

// resolveIDs turns an agent and service account input (each a PRN or a Global ID) into their
// Global IDs. The IDs are used for the Read presence lookup; none of them are written back
// to state.
func (t *agentServiceAccountAssignmentResource) resolveIDs(ctx context.Context,
	agentInput, serviceAccountInput string,
) (agentID string, serviceAccountID string, notFound bool, diags diag.Diagnostics) {
	agent, err := t.client.AgentsClient.GetAgentByID(ctx, &pb.GetAgentByIDRequest{Id: agentInput})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return "", "", true, diags
		}
		diags.AddError("Error resolving agent", err.Error())
		return
	}
	serviceAccount, err := t.client.ServiceAccountsClient.GetServiceAccountByID(ctx, &pb.GetServiceAccountByIDRequest{Id: serviceAccountInput})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return "", "", true, diags
		}
		diags.AddError("Error resolving service account", err.Error())
		return
	}
	return agent.Metadata.Id, serviceAccount.Metadata.Id, false, diags
}

func (t *agentServiceAccountAssignmentResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var assignment AgentServiceAccountAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &assignment)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Create the assignment. AssignServiceAccountToAgent resolves a PRN or a Global ID
	// internally, so the caller's inputs are passed through as-is.
	_, err := t.client.AgentsClient.AssignServiceAccountToAgent(ctx,
		&pb.AssignServiceAccountToAgentRequest{
			AgentId:          assignment.AgentID.ValueString(),
			ServiceAccountId: assignment.ServiceAccountID.ValueString(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error assigning service account to agent",
			err.Error(),
		)
		return
	}

	// Preserve the caller's input values; only the computed id is set.
	assignment.ID = types.StringValue(uuid.New().String())
	resp.Diagnostics.Append(resp.State.Set(ctx, &assignment)...)
}

func (t *agentServiceAccountAssignmentResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state AgentServiceAccountAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// state.AgentID / ServiceAccountID hold the caller's input (PRN or Global ID). Resolve both
	// to Global IDs so the presence check compares like with like.
	agentID, wantID, notFound, diags := t.resolveIDs(ctx,
		state.AgentID.ValueString(), state.ServiceAccountID.ValueString())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// A deleted agent or service account means the assignment is gone; drop it from state so
	// a plan can recreate rather than hard-failing every run.
	if notFound {
		resp.State.RemoveResource(ctx)
		return
	}

	// AgentId narrows the result to this agent's assigned service accounts. Page through all
	// results: a match on a later page must not be missed, or Read would wrongly drop the
	// resource and plan a recreate.
	var present bool
	var after *string
	pageSize := int32(100)
	for {
		found, err := t.client.ServiceAccountsClient.GetServiceAccounts(ctx,
			&pb.GetServiceAccountsRequest{
				AgentId:           &agentID,
				PaginationOptions: &pb.PaginationOptions{First: &pageSize, After: after},
			})
		if err != nil {
			if status.Code(err) == codes.NotFound {
				resp.State.RemoveResource(ctx)
				return
			}

			resp.Diagnostics.AddError(
				"Error reading agent service account assignments",
				err.Error(),
			)
			return
		}

		for _, candidate := range found.ServiceAccounts {
			if candidate.Metadata.Id == wantID {
				present = true
				break
			}
		}
		if present || found.PageInfo == nil || !found.PageInfo.HasNextPage {
			break
		}
		// Guard against a server that claims another page but does not advance the cursor: an
		// empty or unchanged EndCursor would otherwise refetch page one forever. Stop instead
		// of looping.
		if found.PageInfo.EndCursor == nil || *found.PageInfo.EndCursor == "" ||
			(after != nil && *found.PageInfo.EndCursor == *after) {
			break
		}
		after = found.PageInfo.EndCursor
	}
	if !present {
		// The assignment is gone; drop it from state so a re-apply recreates it.
		resp.State.RemoveResource(ctx)
		return
	}

	// Nothing to refresh beyond confirming presence: the two IDs are immutable inputs and the
	// manufactured ID is kept as-is.
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *agentServiceAccountAssignmentResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	// Every other input forces a replacement, so Update is reached only for a switch between
	// an object's Global ID and its PRN, which changes nothing in Phobos. Store the planned
	// form and keep everything else as it was; an unknown planned value keeps the stored one.
	var state, plan AgentServiceAccountAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if isKnownValue(plan.AgentID) {
		state.AgentID = plan.AgentID
	}
	if isKnownValue(plan.ServiceAccountID) {
		state.ServiceAccountID = plan.ServiceAccountID
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ModifyPlan forces a replacement only when either agent_id or service_account_id moves to a
// different object. A switch between a Global ID and a PRN of the same object is an in-place
// update.
func (t *agentServiceAccountAssignmentResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("agent_id"), prnutil.TypeAgent)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("service_account_id"), prnutil.TypeServiceAccount)
}

// ImportState imports an assignment from the composite ID "<agent_id>/<service_account_id>".
// An assignment has no identifier of its own in Phobos.
func (t *agentServiceAccountAssignmentResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	agentID, serviceAccountID, err := parseImportIDPair(req.ID, "agent", "service account")
	if err != nil {
		resp.Diagnostics.AddError(
			"Invalid import ID for phobos_agent_service_account_assignment: "+req.ID,
			"An agent service account assignment is imported as \"<agent_id>/<service_account_id>\", "+
				"where both halves are GIDs: "+err.Error(),
		)
		return
	}

	// The id is manufactured by this provider and means nothing to Phobos, so a fresh one is
	// as correct on import as the one minted on create.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), uuid.New().String())...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("agent_id"), agentID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service_account_id"), serviceAccountID)...)

	// Read runs next and removes the resource if the assignment does not exist, which
	// Terraform reports as an attempt to import a non-existent object.
}

func (t *agentServiceAccountAssignmentResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state AgentServiceAccountAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.AgentsClient.UnassignServiceAccountFromAgent(ctx,
		&pb.UnassignServiceAccountFromAgentRequest{
			AgentId:          state.AgentID.ValueString(),
			ServiceAccountId: state.ServiceAccountID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error unassigning service account from agent",
			err.Error(),
		)
	}
}

// importIDPairParts is the number of slash-separated segments in the composite import ID
// of a resource that joins two objects.
const importIDPairParts = 2

// prnPrefix is the leading marker of a Phobos Resource Name.
const prnPrefix = "prn:"

// parseImportIDPair splits a composite import ID of the form "<first>/<second>" into two
// GIDs, for a resource that joins two objects and has no identifier of its own. first
// and second name the two objects in error messages.
//
// Only GIDs are accepted. A GID never contains a forward slash, which makes splitting on "/"
// unambiguous. PRNs do contain forward slashes (for example "prn:agent:my-org/my-agent"), so
// a pair of PRNs could not be split reliably and is rejected with an explanatory error rather
// than being silently mis-parsed.
func parseImportIDPair(importID, first, second string) (string, string, error) {
	if strings.Contains(importID, prnPrefix) {
		return "", "", fmt.Errorf(
			"PRNs cannot be used to import this resource because they contain forward slashes, "+
				"which makes the two halves of the identifier ambiguous; use the %s GID "+
				"and %s GID instead", first, second)
	}

	parts := strings.Split(importID, "/")
	if len(parts) != importIDPairParts {
		return "", "", fmt.Errorf(
			"expected %d forward-slash separated parts but got %d",
			importIDPairParts, len(parts))
	}

	if parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("neither the %s ID nor the %s ID may be empty", first, second)
	}

	return parts[0], parts[1], nil
}
