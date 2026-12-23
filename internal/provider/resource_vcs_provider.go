package provider

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	vcsAuthTypeAccessToken = "ACCESS_TOKEN"
	vcsAuthTypeOAuth       = "OAUTH"

	// vcsMaxExtraOAuthScopes is the most extra OAuth scopes Phobos accepts.
	vcsMaxExtraOAuthScopes = 40
)

// VCSProviderModel is the model for a VCS provider.
// Fields intentionally omitted: Scope, which follows from organization_id and project_id.
type VCSProviderModel struct {
	ID                    types.String `tfsdk:"id"`
	CreatedBy             types.String `tfsdk:"created_by"`
	Name                  types.String `tfsdk:"name"`
	Description           types.String `tfsdk:"description"`
	OrganizationID        types.String `tfsdk:"organization_id"`
	ProjectID             types.String `tfsdk:"project_id"`
	URL                   types.String `tfsdk:"url"`
	Type                  types.String `tfsdk:"type"`
	AuthType              types.String `tfsdk:"auth_type"`
	PersonalAccessToken   types.String `tfsdk:"personal_access_token"`
	OAuthClientID         types.String `tfsdk:"oauth_client_id"`
	OAuthClientSecret     types.String `tfsdk:"oauth_client_secret"`
	ExtraOAuthScopes      types.Set    `tfsdk:"extra_oauth_scopes"`
	OAuthAuthorizationURL types.String `tfsdk:"oauth_authorization_url"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*vcsProviderResource)(nil)
	_ resource.ResourceWithConfigure      = (*vcsProviderResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*vcsProviderResource)(nil)
	_ resource.ResourceWithImportState    = (*vcsProviderResource)(nil)
	_ resource.ResourceWithValidateConfig = (*vcsProviderResource)(nil)
)

// NewVCSProviderResource is a helper function to simplify the provider implementation.
func NewVCSProviderResource() resource.Resource {
	return &vcsProviderResource{}
}

type vcsProviderResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *vcsProviderResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_vcs_provider"
}

func (t *vcsProviderResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a VCS provider."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the VCS provider.",
				Description:         "String identifier of the VCS provider.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_by": schema.StringAttribute{
				MarkdownDescription: "The email address of the user or account that created this VCS provider.",
				Description:         "The email address of the user or account that created this VCS provider.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the VCS provider.",
				Description:         "The name of the VCS provider.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A description of the VCS provider.",
				Description:         "A description of the VCS provider.",
				Optional:            true,
				Computed:            true,
				// Without a Default, removing the description from the configuration would plan the
				// prior value and leave it in Phobos. "" is what Phobos stores when none is set.
				Default: stringdefault.StaticString(""),
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization that owns the VCS provider. " +
					"Set either `organization_id` or `project_id`.",
				Description: "The ID or PRN of the organization that owns the VCS provider. " +
					"Set either organization_id or project_id.",
				Optional: true,
				// The API has no update for the owner. ModifyPlan forces a replacement when the
				// reference moves to a different object; an ID <-> PRN switch is in place.
			},
			"project_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the project that owns the VCS provider. " +
					"Set either `organization_id` or `project_id`.",
				Description: "The ID or PRN of the project that owns the VCS provider. " +
					"Set either organization_id or project_id.",
				Optional: true,
				// As organization_id.
			},
			"url": schema.StringAttribute{
				MarkdownDescription: "The URL of the VCS host, without a trailing slash. Defaults to the " +
					"public URL of the provider type.",
				Description: "The URL of the VCS host, without a trailing slash. Defaults to the " +
					"public URL of the provider type.",
				Optional: true,
				// Phobos sets the type's public URL when none is given.
				Computed: true,
				PlanModifiers: []planmodifier.String{
					// Keeps the stored URL known in later plans, so the replacement below does not
					// fire on an unknown value.
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplace(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "The type of the VCS provider: `GITLAB` or `GITHUB`.",
				Description:         "The type of the VCS provider: GITLAB or GITHUB.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"auth_type": schema.StringAttribute{
				MarkdownDescription: "How Phobos authenticates to the VCS host: `ACCESS_TOKEN` or `OAUTH`.",
				Description:         "How Phobos authenticates to the VCS host: ACCESS_TOKEN or OAUTH.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"personal_access_token": schema.StringAttribute{
				MarkdownDescription: "The access token for the `ACCESS_TOKEN` type. Write-only: Phobos never returns it.",
				Description:         "The access token for the ACCESS_TOKEN type. Write-only: Phobos never returns it.",
				Optional:            true,
				Sensitive:           true,
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"oauth_client_id": schema.StringAttribute{
				MarkdownDescription: "The OAuth application's client ID for the `OAUTH` type. Write-only: Phobos never returns it.",
				Description:         "The OAuth application's client ID for the OAUTH type. Write-only: Phobos never returns it.",
				Optional:            true,
				Sensitive:           true,
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"oauth_client_secret": schema.StringAttribute{
				MarkdownDescription: "The OAuth application's client secret for the `OAUTH` type. Write-only: Phobos never returns it.",
				Description:         "The OAuth application's client secret for the OAUTH type. Write-only: Phobos never returns it.",
				Optional:            true,
				Sensitive:           true,
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"extra_oauth_scopes": schema.SetAttribute{
				ElementType:         types.StringType,
				MarkdownDescription: "OAuth scopes requested in addition to the type's defaults, for the `OAUTH` type. At most 40.",
				Description:         "OAuth scopes requested in addition to the type's defaults, for the OAUTH type. At most 40.",
				Optional:            true,
				Computed:            true,
				// An empty set, which Phobos returns when none is set, so removing the scopes
				// from the configuration clears them. The update sends them as a present list,
				// which Phobos replaces even when empty.
				Default: setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			},
			"oauth_authorization_url": schema.StringAttribute{
				MarkdownDescription: "For the `OAUTH` type, the URL to open in a browser to authorize Phobos after " +
					"the VCS provider is created. Only known after create: empty after an import.",
				Description: "For the OAUTH type, the URL to open in a browser to authorize Phobos after " +
					"the VCS provider is created. Only known after create: empty after an import.",
				Computed: true,
				// Phobos returns it only from the create call, so later plans keep the stored value.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *vcsProviderResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig checks at plan time the rules Phobos enforces at apply, so a replacement
// cannot delete the old VCS provider and then fail to create the new one. Values unknown
// until apply are not checked.
func (t *vcsProviderResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config VCSProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, e := range validateVCSProvider(config) {
		resp.Diagnostics.AddAttributeError(e.path, e.summary, e.detail)
	}
}

// validateVCSProvider returns the rule violations in a VCS provider configuration.
func validateVCSProvider(config VCSProviderModel) []attributeError {
	var errs []attributeError
	add := func(attribute, summary, detail string) {
		errs = append(errs, attributeError{path.Root(attribute), summary, detail})
	}

	if isKnownValue(config.Name) && !phobosNameRegex.MatchString(config.Name.ValueString()) {
		add("name", "Invalid VCS provider name", fmt.Sprintf("%q is not a valid name. A name may contain only "+
			"lowercase letters, digits, - and _, cannot start or end with - or _, and is at most 64 characters.",
			config.Name.ValueString()))
	}
	if isKnownValue(config.Description) && len(config.Description.ValueString()) > phobosMaxDescriptionLength {
		add("description", "Description too long",
			fmt.Sprintf("Phobos accepts a description of at most %d characters.", phobosMaxDescriptionLength))
	}

	// Phobos has no global VCS providers, so exactly one owner is required.
	if config.OrganizationID.IsNull() == config.ProjectID.IsNull() {
		add("organization_id", "Exactly one owner is required",
			"Set either organization_id, for a VCS provider of the organization, or project_id, for one of the project.")
	}

	if isKnownValue(config.Type) {
		if v := config.Type.ValueString(); v != pb.VcsProviderType_GITLAB.String() && v != pb.VcsProviderType_GITHUB.String() {
			add("type", "Invalid VCS provider type", fmt.Sprintf("%q is not a valid type. Use GITLAB or GITHUB.", v))
		}
	}

	if isKnownValue(config.URL) {
		if err := validateVCSProviderURL(config.URL.ValueString()); err != nil {
			add("url", "Invalid VCS provider URL", err.Error())
		}
	}

	scopes := -1 // unknown
	if !config.ExtraOAuthScopes.IsUnknown() {
		scopes = len(config.ExtraOAuthScopes.Elements())
	}

	if !isKnownValue(config.AuthType) {
		return errs
	}
	switch config.AuthType.ValueString() {
	case vcsAuthTypeOAuth:
		if config.OAuthClientID.IsNull() || config.OAuthClientSecret.IsNull() {
			add("oauth_client_id", "OAuth client required",
				"The OAUTH type needs oauth_client_id and oauth_client_secret.")
		}
		if !config.PersonalAccessToken.IsNull() {
			add("personal_access_token", "Access token not allowed",
				"The OAUTH type does not use personal_access_token. Remove it.")
		}
		if scopes > vcsMaxExtraOAuthScopes {
			add("extra_oauth_scopes", "Too many OAuth scopes",
				fmt.Sprintf("Phobos accepts at most %d extra OAuth scopes.", vcsMaxExtraOAuthScopes))
		}
	case vcsAuthTypeAccessToken:
		if config.PersonalAccessToken.IsNull() {
			add("personal_access_token", "Access token required",
				"The ACCESS_TOKEN type needs personal_access_token.")
		}
		if !config.OAuthClientID.IsNull() || !config.OAuthClientSecret.IsNull() {
			add("oauth_client_id", "OAuth client not allowed",
				"The ACCESS_TOKEN type does not use oauth_client_id or oauth_client_secret. Remove them.")
		}
		if scopes > 0 {
			add("extra_oauth_scopes", "OAuth scopes not allowed",
				"The ACCESS_TOKEN type does not use extra_oauth_scopes. Remove them.")
		}
	default:
		add("auth_type", "Invalid auth type", fmt.Sprintf("%q is not a valid auth type. Use ACCESS_TOKEN or OAUTH.",
			config.AuthType.ValueString()))
	}
	return errs
}

// validateVCSProviderURL applies the parsing Phobos applies to a VCS host URL. A trailing
// slash is rejected: Phobos removes it, so the stored URL would never match the configuration.
func validateVCSProviderURL(v string) error {
	u, err := url.ParseRequestURI(v)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%q is not a valid URL: it needs a scheme and a host, for example https://gitlab.example.com", v)
	}
	if strings.HasSuffix(u.Path, "/") {
		return fmt.Errorf("remove the trailing slash from %q: Phobos stores the URL without it", v)
	}
	return nil
}

// ModifyPlan forces a replacement only when organization_id or project_id moves to a
// different object. A switch between an ID and a PRN of the same object is an in-place update.
func (t *vcsProviderResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("project_id"), prnutil.TypeProject)
}

func (t *vcsProviderResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var vcsProvider VCSProviderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &vcsProvider)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var scopes []string
	resp.Diagnostics.Append(vcsProvider.ExtraOAuthScopes.ElementsAs(ctx, &scopes, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The scope and enums are always sent: their proto zero values are GLOBAL, GITLAB and
	// ACCESS_TOKEN. Secrets are sent only when set, because Phobos rejects a secret of the
	// other auth type even when empty.
	input := &pb.CreateVCSProviderRequest{
		Name:                vcsProvider.Name.ValueString(),
		Description:         vcsProvider.Description.ValueString(),
		Type:                pb.VcsProviderType(pb.VcsProviderType_value[vcsProvider.Type.ValueString()]),
		AuthType:            pb.VcsProviderAuthType(pb.VcsProviderAuthType_value[vcsProvider.AuthType.ValueString()]),
		PersonalAccessToken: vcsProvider.PersonalAccessToken.ValueStringPointer(),
		OauthClientId:       vcsProvider.OAuthClientID.ValueStringPointer(),
		OauthClientSecret:   vcsProvider.OAuthClientSecret.ValueStringPointer(),
		ExtraOauthScopes:    scopes,
	}
	// Unset, the URL is unknown until Phobos sets the type's public URL.
	if isKnownValue(vcsProvider.URL) {
		input.Url = new(vcsProvider.URL.ValueString())
	}
	if isKnownValue(vcsProvider.ProjectID) {
		input.Scope = pb.ScopeType_PROJECT
		input.ProjectId = new(vcsProvider.ProjectID.ValueString())
	} else {
		input.Scope = pb.ScopeType_ORGANIZATION
		input.OrganizationId = new(vcsProvider.OrganizationID.ValueString())
	}

	created, err := t.client.VCSProvidersClient.CreateVCSProvider(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating VCS provider",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := vcsProvider.OrganizationID, vcsProvider.ProjectID
	resp.Diagnostics.Append(t.copyVCSProvider(ctx, created.VcsProvider, &vcsProvider)...)
	// The API acted on the planned references, so the planned forms are kept.
	t.keepPlannedOwner(created.VcsProvider, plannedOrganizationID, plannedProjectID, &vcsProvider)
	// Only the create call returns the authorization URL.
	vcsProvider.OAuthAuthorizationURL = types.StringValue(created.GetOauthAuthorizationUrl())
	resp.Diagnostics.Append(resp.State.Set(ctx, vcsProvider)...)
}

func (t *vcsProviderResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state VCSProviderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.VCSProvidersClient.GetVCSProviderByID(ctx,
		&pb.GetVCSProviderByIDRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading VCS provider",
			err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(t.copyVCSProvider(ctx, found, &state)...)
	// The owner is set here, not in copyVCSProvider: Read keeps or refreshes the stored form,
	// Create and Update keep the planned value. Only the owning scope's attribute is set, as
	// in the configuration.
	parentPRNPath := prnutil.MustParseAny(found.Metadata.Prn).ParentPath()
	if found.Scope == pb.ScopeType_PROJECT.String() {
		state.ProjectID = keepOrRefresh(state.ProjectID, found.GetProjectId(), prnutil.TypeProject.Build(parentPRNPath))
		state.OrganizationID = types.StringNull()
	} else {
		state.OrganizationID = keepOrRefresh(state.OrganizationID, found.OrganizationId,
			prnutil.TypeOrganization.Build(parentPRNPath))
		state.ProjectID = types.StringNull()
	}
	// Phobos returns the authorization URL only on create, so it is kept, and empty after an import.
	if state.OAuthAuthorizationURL.IsNull() {
		state.OAuthAuthorizationURL = types.StringValue("")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *vcsProviderResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan, state VCSProviderModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Everything else forces a replacement, so it is not sent here.
	updateReq := &pb.UpdateVCSProviderRequest{
		Id:          plan.ID.ValueString(),
		Description: new(plan.Description.ValueString()),
	}

	// Secrets are write-only, so they are sent only when the configuration changed them. That
	// also spares an access token check against the VCS host on every other update.
	if !plan.PersonalAccessToken.IsNull() && !plan.PersonalAccessToken.Equal(state.PersonalAccessToken) {
		updateReq.PersonalAccessToken = plan.PersonalAccessToken.ValueStringPointer()
	}
	if !plan.OAuthClientID.IsNull() && !plan.OAuthClientID.Equal(state.OAuthClientID) {
		updateReq.OauthClientId = plan.OAuthClientID.ValueStringPointer()
	}
	if !plan.OAuthClientSecret.IsNull() && !plan.OAuthClientSecret.Equal(state.OAuthClientSecret) {
		updateReq.OauthClientSecret = plan.OAuthClientSecret.ValueStringPointer()
	}

	// The scopes are sent as a present list, which Phobos replaces even when empty: that is how
	// removing them clears them. Only the OAUTH type has scopes.
	if plan.AuthType.ValueString() == vcsAuthTypeOAuth {
		scopes := []string{}
		resp.Diagnostics.Append(plan.ExtraOAuthScopes.ElementsAs(ctx, &scopes, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		updateReq.ExtraOauthScopes = &pb.StringList{Values: scopes}
	}

	updated, err := t.client.VCSProvidersClient.UpdateVCSProvider(ctx, updateReq)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating VCS provider",
			err.Error(),
		)
		return
	}

	plannedOrganizationID, plannedProjectID := plan.OrganizationID, plan.ProjectID
	resp.Diagnostics.Append(t.copyVCSProvider(ctx, updated, &plan)...)
	// The API acted on the planned references, so the planned forms are kept.
	t.keepPlannedOwner(updated, plannedOrganizationID, plannedProjectID, &plan)
	// Not returned by the update: the stored value is kept.
	plan.OAuthAuthorizationURL = state.OAuthAuthorizationURL
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *vcsProviderResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state VCSProviderModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.VCSProvidersClient.DeleteVCSProvider(ctx,
		&pb.DeleteVCSProviderRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		// Handle the case that the VCS provider no longer exists.
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting VCS provider",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *vcsProviderResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// keepPlannedOwner sets the owner reference after Create or Update: the planned form of the
// owning scope's attribute, and null for the other.
func (t *vcsProviderResource) keepPlannedOwner(src *pb.VCSProvider, plannedOrganizationID,
	plannedProjectID types.String, dest *VCSProviderModel,
) {
	if src.Scope == pb.ScopeType_PROJECT.String() {
		dest.ProjectID = keepPlanned(plannedProjectID, src.GetProjectId())
		dest.OrganizationID = types.StringNull()
		return
	}
	dest.OrganizationID = keepPlanned(plannedOrganizationID, src.OrganizationId)
	dest.ProjectID = types.StringNull()
}

// copyVCSProvider copies the contents of a VCS provider returned by Phobos into a Terraform
// plan or state. The owner references and the authorization URL are set by the callers.
func (t *vcsProviderResource) copyVCSProvider(ctx context.Context, src *pb.VCSProvider,
	dest *VCSProviderModel,
) (diags diag.Diagnostics) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.CreatedBy = types.StringValue(src.CreatedBy)
	dest.Name = types.StringValue(src.Name)
	dest.Description = types.StringValue(src.Description)
	dest.URL = types.StringValue(src.Url)
	dest.Type = types.StringValue(src.Type)
	dest.AuthType = types.StringValue(src.AuthType)
	// An empty list is stored as an empty set, matching the attribute's default.
	scopes := src.ExtraOauthScopes
	if scopes == nil {
		scopes = []string{}
	}
	dest.ExtraOAuthScopes, diags = types.SetValueFrom(ctx, types.StringType, scopes)
	// The personal access token and the OAuth client are write-only, so they are not copied.
	return diags
}
