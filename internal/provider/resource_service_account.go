package provider

import (
	"context"
	"fmt"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// maximumTrustPolicies is the most OIDC trust policies Phobos accepts on a service account.
	maximumTrustPolicies = 10

	// boundClaimsTypeString and boundClaimsTypeGlob are the ways Phobos matches bound claims.
	// boundClaimsTypeString is what Phobos uses when none is given.
	boundClaimsTypeString = "STRING"
	boundClaimsTypeGlob   = "GLOB"
)

// OIDCTrustPolicyModel is the model for a trust policy.
type OIDCTrustPolicyModel struct {
	BoundClaims     map[string]types.String `tfsdk:"bound_claims"`
	BoundClaimsType types.String            `tfsdk:"bound_claims_type"`
	Issuer          types.String            `tfsdk:"issuer"`
}

// ServiceAccountModel is the model for a service account.
// Fields intentionally omitted: Scope (it follows from organization_id and project_id) and
// CreatedBy.
type ServiceAccountModel struct {
	ID                types.String           `tfsdk:"id"`
	Name              types.String           `tfsdk:"name"`
	Description       types.String           `tfsdk:"description"`
	OrganizationID    types.String           `tfsdk:"organization_id"`
	ProjectID         types.String           `tfsdk:"project_id"`
	OIDCTrustPolicies []OIDCTrustPolicyModel `tfsdk:"oidc_trust_policies"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*serviceAccountResource)(nil)
	_ resource.ResourceWithConfigure      = (*serviceAccountResource)(nil)
	_ resource.ResourceWithImportState    = (*serviceAccountResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*serviceAccountResource)(nil)
	_ resource.ResourceWithValidateConfig = (*serviceAccountResource)(nil)
)

// NewServiceAccountResource is a helper function to simplify the provider implementation.
func NewServiceAccountResource() resource.Resource {
	return &serviceAccountResource{}
}

type serviceAccountResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *serviceAccountResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_service_account"
}

func (t *serviceAccountResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a service account."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the service account.",
				Description:         "String identifier of the service account.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the service account.",
				Description:         "The name of the service account.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the service account.",
				Description:         "A description of the service account.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization of an organization service account. " +
					"Set at most one of `organization_id` and `project_id`; with neither, the service account is global.",
				Description: "The ID or PRN of the organization of an organization service account. " +
					"Set at most one of organization_id and project_id; with neither, the service account is global.",
				Optional: true,
				// The API has no update for the scope. ModifyPlan forces a replacement when
				// organization_id is set, removed or moves to a different organization; a switch
				// between the organization's ID and its PRN is an in-place update.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project of a project service account. " +
					"Set at most one of `organization_id` and `project_id`; with neither, the service account is global.",
				Description: "The ID or PRN of the project of a project service account. " +
					"Set at most one of organization_id and project_id; with neither, the service account is global.",
				Optional: true,
				// As for organization_id, ModifyPlan forces a replacement for a different project.
			},
			"oidc_trust_policies": schema.ListNestedAttribute{
				MarkdownDescription: "OIDC trust policies for this service account, at least 1 and at most 10.",
				Description:         "OIDC trust policies for this service account, at least 1 and at most 10.",
				Required:            true,
				// Can be updated in place, so no RequiresReplace plan modifier. The update replaces the
				// whole list.
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"bound_claims": schema.MapAttribute{
							ElementType:         types.StringType,
							MarkdownDescription: "Bound claims for this trust policy, at least one.",
							Description:         "Bound claims for this trust policy, at least one.",
							Required:            true,
						},
						"bound_claims_type": schema.StringAttribute{
							MarkdownDescription: "How the bound claims are matched: `STRING` (exact match) or `GLOB` " +
								"(a claim value may contain the wildcard `*`, but cannot be only `*`). Defaults to `STRING`.",
							Description: "How the bound claims are matched: STRING (exact match) or GLOB " +
								"(a claim value may contain the wildcard *, but cannot be only *). Defaults to STRING.",
							Optional: true,
							Computed: true,
							// STRING is what Phobos stores when none is given, so removing the attribute
							// plans the value Phobos has.
							Default: stringdefault.StaticString(boundClaimsTypeString),
						},
						"issuer": schema.StringAttribute{
							MarkdownDescription: "Issuer URL for this trust policy.",
							Description:         "Issuer URL for this trust policy.",
							Required:            true,
						},
					},
				},
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *serviceAccountResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ModifyPlan forces a replacement only when organization_id or project_id moves to a
// different object, or is set or removed, which changes the scope. A switch between an ID
// and a PRN of the same object is an in-place update.
func (t *serviceAccountResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

// ValidateConfig rejects at plan time what Phobos refuses at apply: an invalid name or
// description, both organization_id and project_id set, and trust policies Phobos does not
// accept (internal/models/serviceaccount.go in phobos-api). A failed create after a
// replacement's delete would leave no service account. A value unknown until apply is not
// checked.
func (t *serviceAccountResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var organizationID, projectID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("organization_id"), &organizationID)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("project_id"), &projectID)...)
	var policies types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("oidc_trust_policies"), &policies)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateNameAndDescription(ctx, req.Config, &resp.Diagnostics)

	if isKnownValue(organizationID) && isKnownValue(projectID) {
		resp.Diagnostics.AddAttributeError(path.Root("project_id"), "Conflicting service account scope",
			"Set organization_id for an organization service account or project_id for a project "+
				"service account, not both.")
	}

	if policies.IsNull() || policies.IsUnknown() {
		return
	}
	elements := policies.Elements()
	switch {
	case len(elements) == 0:
		resp.Diagnostics.AddAttributeError(path.Root("oidc_trust_policies"), "No OIDC trust policy",
			"Phobos requires at least one OIDC trust policy.")
	case len(elements) > maximumTrustPolicies:
		resp.Diagnostics.AddAttributeError(path.Root("oidc_trust_policies"), "Too many OIDC trust policies",
			fmt.Sprintf("Phobos accepts at most %d OIDC trust policies, got %d.", maximumTrustPolicies, len(elements)))
	}
	for i, element := range elements {
		policy, ok := element.(basetypes.ObjectValue)
		if !ok || policy.IsNull() || policy.IsUnknown() {
			continue
		}
		p := path.Root("oidc_trust_policies").AtListIndex(i)
		attrs := policy.Attributes()
		issuer, _ := attrs["issuer"].(types.String)
		boundClaims, _ := attrs["bound_claims"].(types.Map)
		boundClaimsType, _ := attrs["bound_claims_type"].(types.String)
		for _, problem := range trustPolicyProblems(issuer, boundClaims, boundClaimsType) {
			resp.Diagnostics.AddAttributeError(p.AtName(problem.attribute), "Invalid OIDC trust policy", problem.detail)
		}
	}
}

// trustPolicyProblem is one rule a trust policy breaks, on the named attribute.
type trustPolicyProblem struct {
	attribute string
	detail    string
}

// trustPolicyProblems returns the rules Phobos enforces on a trust policy that it breaks.
// Unknown and null values are not checked: an unset bound_claims_type is the default STRING.
func trustPolicyProblems(issuer types.String, boundClaims types.Map, boundClaimsType types.String) []trustPolicyProblem {
	var problems []trustPolicyProblem
	if isKnownValue(issuer) {
		if v := issuer.ValueString(); v == "" {
			problems = append(problems, trustPolicyProblem{"issuer", "The issuer URL is required."})
		} else if _, err := url.ParseRequestURI(v); err != nil {
			problems = append(problems, trustPolicyProblem{"issuer", fmt.Sprintf("%q is not a valid issuer URL.", v)})
		}
	}
	isGlob := false
	if isKnownValue(boundClaimsType) {
		switch boundClaimsType.ValueString() {
		case boundClaimsTypeString:
		case boundClaimsTypeGlob:
			isGlob = true
		default:
			problems = append(problems, trustPolicyProblem{"bound_claims_type",
				fmt.Sprintf("bound_claims_type must be %s or %s, got %q.", boundClaimsTypeString, boundClaimsTypeGlob,
					boundClaimsType.ValueString())})
		}
	}
	if !boundClaims.IsNull() && !boundClaims.IsUnknown() {
		if len(boundClaims.Elements()) == 0 {
			problems = append(problems, trustPolicyProblem{"bound_claims", "A trust policy needs at least one bound claim."})
		}
		if isGlob {
			for k, v := range boundClaims.Elements() {
				if s, ok := v.(types.String); ok && isKnownValue(s) && s.ValueString() == "*" {
					problems = append(problems, trustPolicyProblem{"bound_claims",
						fmt.Sprintf("The claim %q cannot be only the wildcard character * in a GLOB trust policy.", k)})
				}
			}
		}
	}
	return problems
}

func (t *serviceAccountResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var serviceAccount ServiceAccountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &serviceAccount)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope follows from which parent is set, and is always sent: the proto's zero value
	// is GLOBAL.
	request := &pb.CreateServiceAccountRequest{
		Name:              serviceAccount.Name.ValueString(),
		Description:       serviceAccount.Description.ValueString(),
		Scope:             pb.ScopeType_GLOBAL,
		OidcTrustPolicies: trustPoliciesToProto(serviceAccount.OIDCTrustPolicies),
	}
	switch {
	case isKnownValue(serviceAccount.ProjectID):
		request.Scope = pb.ScopeType_PROJECT
		request.ProjectId = new(serviceAccount.ProjectID.ValueString())
	case isKnownValue(serviceAccount.OrganizationID):
		request.Scope = pb.ScopeType_ORGANIZATION
		request.OrgId = new(serviceAccount.OrganizationID.ValueString())
	}

	created, err := t.client.ServiceAccountsClient.CreateServiceAccount(ctx, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating service account",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := serviceAccount.OrganizationID, serviceAccount.ProjectID
	t.copyServiceAccount(created, &serviceAccount)
	// The API acted on the planned references, so the planned forms are kept.
	serviceAccount.OrganizationID = keepPlanned(plannedOrganizationID, created.GetOrganizationId())
	serviceAccount.ProjectID = keepPlanned(plannedProjectID, created.GetProjectId())
	resp.Diagnostics.Append(resp.State.Set(ctx, serviceAccount)...)
}

func (t *serviceAccountResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state ServiceAccountModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.ServiceAccountsClient.GetServiceAccountByID(ctx,
		&pb.GetServiceAccountByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading service account",
			err.Error(),
		)
		return
	}

	t.copyServiceAccount(found, &state)
	// organization_id and project_id are set here, not in copyServiceAccount: Read keeps or
	// refreshes the stored form, Create and Update keep the planned value. The service
	// account's PRN parent path is the organization's or the project's path.
	parentPath := prnutil.MustParseAny(found.Metadata.Prn).ParentPath()
	organizationID, projectID := types.StringNull(), types.StringNull()
	switch found.Scope {
	case pb.ScopeType_ORGANIZATION.String():
		organizationID = keepOrRefresh(state.OrganizationID, found.GetOrganizationId(),
			prnutil.TypeOrganization.Build(parentPath))
	case pb.ScopeType_PROJECT.String():
		projectID = keepOrRefresh(state.ProjectID, found.GetProjectId(),
			prnutil.TypeProject.Build(parentPath))
	}
	state.OrganizationID, state.ProjectID = organizationID, projectID
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *serviceAccountResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan ServiceAccountModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name, organization_id and project_id force replacement, so they are not sent here. The
	// trust policies are never empty (ValidateConfig), so the update always replaces them.
	updated, err := t.client.ServiceAccountsClient.UpdateServiceAccount(ctx,
		&pb.UpdateServiceAccountRequest{
			Id:                plan.ID.ValueString(),
			Description:       new(plan.Description.ValueString()),
			OidcTrustPolicies: trustPoliciesToProto(plan.OIDCTrustPolicies),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating service account",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := plan.OrganizationID, plan.ProjectID
	t.copyServiceAccount(updated, &plan)
	// The API acted on the planned references, so the planned forms are kept.
	plan.OrganizationID = keepPlanned(plannedOrganizationID, updated.GetOrganizationId())
	plan.ProjectID = keepPlanned(plannedProjectID, updated.GetProjectId())
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *serviceAccountResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state ServiceAccountModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.ServiceAccountsClient.DeleteServiceAccount(ctx,
		&pb.DeleteServiceAccountRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting service account",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *serviceAccountResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyServiceAccount copies the contents of a service account returned by Phobos into a
// Terraform plan or state. organization_id and project_id are set by the callers.
func (t *serviceAccountResource) copyServiceAccount(src *pb.ServiceAccount, dest *ServiceAccountModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)

	newPolicies := []OIDCTrustPolicyModel{}
	for _, trustPolicy := range src.OidcTrustPolicies {
		// A policy stored without a type is matched as STRING, so it reads back as STRING.
		boundClaimsType := boundClaimsTypeString
		if trustPolicy.BoundClaimsType != nil {
			boundClaimsType = trustPolicy.BoundClaimsType.String()
		}
		newPolicy := OIDCTrustPolicyModel{
			BoundClaims:     make(map[string]types.String),
			BoundClaimsType: types.StringValue(boundClaimsType),
			Issuer:          types.StringValue(trustPolicy.Issuer),
		}
		for boundClaimKey, boundClaimValue := range trustPolicy.BoundClaims {
			newPolicy.BoundClaims[boundClaimKey] = types.StringValue(boundClaimValue)
		}
		newPolicies = append(newPolicies, newPolicy)
	}
	dest.OIDCTrustPolicies = newPolicies
}

// trustPoliciesToProto converts from OIDCTrustPolicyModel to the proto equivalent. The bound
// claims type is always sent, so what Phobos stores is what the plan holds.
func trustPoliciesToProto(models []OIDCTrustPolicyModel) []*pb.OIDCTrustPolicy {
	var result []*pb.OIDCTrustPolicy
	for _, model := range models {
		boundClaims := map[string]string{}
		for k, v := range model.BoundClaims {
			boundClaims[k] = v.ValueString()
		}
		boundClaimsType := pb.BoundClaimsType_STRING
		if model.BoundClaimsType.ValueString() == boundClaimsTypeGlob {
			boundClaimsType = pb.BoundClaimsType_GLOB
		}
		result = append(result, &pb.OIDCTrustPolicy{
			Issuer:          model.Issuer.ValueString(),
			BoundClaims:     boundClaims,
			BoundClaimsType: boundClaimsType.Enum(),
		})
	}
	return result
}
