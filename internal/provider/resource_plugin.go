package provider

import (
	"context"
	"fmt"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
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

// PluginModel is the model for a plugin in the plugin registry.
// Fields intentionally omitted: CreatedBy, and the plugin's versions and platforms, which are
// published with the Phobos CLI.
type PluginModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	OrganizationID types.String `tfsdk:"organization_id"`
	RepositoryURL  types.String `tfsdk:"repository_url"`
	Private        types.Bool   `tfsdk:"private"`
}

// Ensure provider defined types fully satisfy framework interfaces
var (
	_ resource.Resource                   = (*pluginResource)(nil)
	_ resource.ResourceWithConfigure      = (*pluginResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*pluginResource)(nil)
	_ resource.ResourceWithImportState    = (*pluginResource)(nil)
	_ resource.ResourceWithValidateConfig = (*pluginResource)(nil)
)

// NewPluginResource is a helper function to simplify the provider implementation.
func NewPluginResource() resource.Resource {
	return &pluginResource{}
}

type pluginResource struct {
	client *client.Client
}

// Metadata returns the full name of the resource, including prefix, underscore, instance name.
func (t *pluginResource) Metadata(_ context.Context,
	_ resource.MetadataRequest, resp *resource.MetadataResponse,
) {
	resp.TypeName = "phobos_plugin"
}

func (t *pluginResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	description := "Defines and manages a plugin in an organization's plugin registry."

	resp.Schema = schema.Schema{
		Version:             1,
		MarkdownDescription: description,
		Description:         description,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "String identifier of the plugin.",
				Description:         "String identifier of the plugin.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the plugin.",
				Description:         "The name of the plugin.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"organization_id": schema.StringAttribute{
				MarkdownDescription: "The ID or PRN of the organization whose registry holds the plugin.",
				Description:         "The ID or PRN of the organization whose registry holds the plugin.",
				Required:            true,
				// The API has no update for the organization. ModifyPlan forces a replacement when
				// organization_id moves to a different organization; a switch between the
				// organization's ID and its PRN is an in-place update.
			},
			"repository_url": schema.StringAttribute{
				MarkdownDescription: "The URL of the repository where the plugin's source can be found.",
				Description:         "The URL of the repository where the plugin's source can be found.",
				Optional:            true,
				// Computed with the API's own default, so leaving it unset stores "", and removing
				// it from the configuration clears it.
				Computed: true,
				Default:  stringdefault.StaticString(""),
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
			"private": schema.BoolAttribute{
				MarkdownDescription: "Whether the plugin is visible only to members of its organization. Defaults to false.",
				Description:         "Whether the plugin is visible only to members of its organization. Defaults to false.",
				Optional:            true,
				// Computed with false, which is what an unset value already sends to Phobos.
				Computed: true,
				Default:  booldefault.StaticBool(false),
				// Can be updated in place, so no RequiresReplace plan modifier.
			},
		},
	}
}

// Configure lets the provider implement the ResourceWithConfigure interface.
func (t *pluginResource) Configure(_ context.Context,
	req resource.ConfigureRequest, _ *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	t.client = req.ProviderData.(*client.Client)
}

// ValidateConfig checks at plan time the rules Phobos enforces at apply, so a replacement
// cannot delete the old plugin and then fail to create the new one. Values unknown until
// apply are not checked.
func (t *pluginResource) ValidateConfig(ctx context.Context,
	req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse,
) {
	var config PluginModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, e := range validatePlugin(config) {
		resp.Diagnostics.AddAttributeError(e.path, e.summary, e.detail)
	}
}

// validatePlugin returns the rule violations in a plugin configuration.
func validatePlugin(config PluginModel) []attributeError {
	var errs []attributeError
	if isKnownValue(config.Name) && !phobosNameRegex.MatchString(config.Name.ValueString()) {
		errs = append(errs, attributeError{path.Root("name"), "Invalid plugin name",
			fmt.Sprintf("%q is not a valid name. A name may contain only lowercase letters, digits, - and _, "+
				"cannot start or end with - or _, and is at most 64 characters.", config.Name.ValueString())})
	}
	if isKnownValue(config.RepositoryURL) && config.RepositoryURL.ValueString() != "" {
		if _, err := url.ParseRequestURI(config.RepositoryURL.ValueString()); err != nil {
			errs = append(errs, attributeError{path.Root("repository_url"), "Invalid repository URL",
				fmt.Sprintf("%q is not a valid URL: %s", config.RepositoryURL.ValueString(), err)})
		}
	}
	return errs
}

// ModifyPlan forces a replacement only when organization_id moves to a different object. A
// switch between an ID and a PRN of the same organization is an in-place update.
func (t *pluginResource) ModifyPlan(ctx context.Context,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse,
) {
	requireReplaceIfDifferentObject(ctx, t.client, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
}

func (t *pluginResource) Create(ctx context.Context,
	req resource.CreateRequest, resp *resource.CreateResponse,
) {
	var plugin PluginModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plugin)...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := t.client.PluginRegistryClient.CreatePlugin(ctx,
		&pb.CreatePluginRequest{
			Name:           plugin.Name.ValueString(),
			OrganizationId: plugin.OrganizationID.ValueString(),
			RepositoryUrl:  plugin.RepositoryURL.ValueString(),
			Private:        plugin.Private.ValueBool(),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating plugin",
			err.Error(),
		)
		return
	}

	plannedOrganizationID := plugin.OrganizationID
	t.copyPlugin(created, &plugin)
	// The API acted on the planned reference, so the planned form is kept.
	plugin.OrganizationID = keepPlanned(plannedOrganizationID, created.OrganizationId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plugin)...)
}

func (t *pluginResource) Read(ctx context.Context,
	req resource.ReadRequest, resp *resource.ReadResponse,
) {
	var state PluginModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := t.client.PluginRegistryClient.GetPluginByID(ctx,
		&pb.GetPluginByIdRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading plugin",
			err.Error(),
		)
		return
	}

	t.copyPlugin(found, &state)
	// organization_id is set here, not in copyPlugin: Read keeps or refreshes the stored form,
	// Create and Update keep the planned value.
	state.OrganizationID = keepOrRefresh(state.OrganizationID, found.OrganizationId,
		prnutil.TypeOrganization.Build(prnutil.MustParseAny(found.Metadata.Prn).ParentPath()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (t *pluginResource) Update(ctx context.Context,
	req resource.UpdateRequest, resp *resource.UpdateResponse,
) {
	var plan PluginModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Name and organization_id both force replacement, so they are not sent here.
	updated, err := t.client.PluginRegistryClient.UpdatePlugin(ctx,
		&pb.UpdatePluginRequest{
			Id:            plan.ID.ValueString(),
			RepositoryUrl: new(plan.RepositoryURL.ValueString()),
			Private:       new(plan.Private.ValueBool()),
		})
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating plugin",
			err.Error(),
		)
		return
	}

	plannedOrganizationID := plan.OrganizationID
	t.copyPlugin(updated, &plan)
	// The API acted on the planned reference, so the planned form is kept.
	plan.OrganizationID = keepPlanned(plannedOrganizationID, updated.OrganizationId)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (t *pluginResource) Delete(ctx context.Context,
	req resource.DeleteRequest, resp *resource.DeleteResponse,
) {
	var state PluginModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := t.client.PluginRegistryClient.DeletePlugin(ctx,
		&pb.DeletePluginRequest{
			Id: state.ID.ValueString(),
		})
	if err != nil {
		// Handle the case that the plugin no longer exists.
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error deleting plugin",
			err.Error(),
		)
	}
}

// ImportState helps the provider implement the ResourceWithImportState interface.
func (t *pluginResource) ImportState(ctx context.Context,
	req resource.ImportStateRequest, resp *resource.ImportStateResponse,
) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// copyPlugin copies the contents of a plugin returned by Phobos into a Terraform plan or
// state. organization_id is set by the callers.
func (t *pluginResource) copyPlugin(src *pb.Plugin, dest *PluginModel) {
	dest.ID = types.StringValue(src.Metadata.Id)
	dest.Name = types.StringValue(src.Name)
	dest.RepositoryURL = types.StringValue(src.RepositoryUrl)
	dest.Private = types.BoolValue(src.Private)
}
