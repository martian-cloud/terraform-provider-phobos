// Package provider contains the Phobos provider configuration.
package provider

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	svchost "github.com/hashicorp/terraform-svchost"

	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client/token"
)

// Ensure provider defined types fully satisfy framework interfaces
var _ provider.Provider = (*phobosProvider)(nil)

// Default scheme/protocol if user supplies only a host name.
const scheme string = "https://"

// New creates a new instance of the Phobos provider
func New() provider.Provider {
	return &phobosProvider{
		version: Version,
	}
}

// phobosProvider satisfies the provider.Provider interface and usually is included
// with all Resource and DataSource implementations.
type phobosProvider struct {
	// client is the Phobos client for gRPC.
	client *client.Client
	// version is set to the provider version on release, "dev" when the
	// provider is built and ran locally, and "test" when running acceptance
	// testing.
	version string
	// configured is set to true at the end of the Configure method.
	// This can be used in Resource and DataSource implementations to verify
	// that the provider was previously configured.
	configured bool
}

func (p *phobosProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "phobos"
}

func (p *phobosProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	description := "Phobos Terraform Provider is used to interact with a Phobos instance using HCL."
	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"host": schema.StringAttribute{
				Description:         "Host name of the Phobos API (e.g. https://phobos.example.com)",
				MarkdownDescription: "This is the hostname for the Phobos API (e.g. https://phobos.example.com).",
				Optional:            true,
			},
			"static_token": schema.StringAttribute{
				Description:         "Static token to authenticate with the Phobos API",
				MarkdownDescription: "A static token to use to authenticate with the Phobos API.",
				Optional:            true,
				Sensitive:           true,
			},
			"service_account_id": schema.StringAttribute{
				Description:         "Service account ID (PRN or GID) to use for authenticating with the Phobos API",
				MarkdownDescription: "A Service account ID (PRN or GID) to use for authenticating with the Phobos API.",
				Optional:            true,
			},
			"service_account_token": schema.StringAttribute{
				Description:         "Service account token to use for authenticating with the Phobos API",
				MarkdownDescription: "A Service account token to use for authenticating with the Phobos API.",
				Optional:            true,
				Sensitive:           true,
			},
			"tls_skip_verify": schema.BoolAttribute{
				Description:         "Skip TLS certificate verification when connecting to the Phobos API",
				MarkdownDescription: "Skip TLS certificate verification when connecting to the Phobos API. For development use only.",
				Optional:            true,
			},
		},
	}
}

// providerData can be used to store data from the Terraform configuration.
type providerData struct {
	Host                types.String `tfsdk:"host"`
	StaticToken         types.String `tfsdk:"static_token"`
	ServiceAccountID    types.String `tfsdk:"service_account_id"`
	ServiceAccountToken types.String `tfsdk:"service_account_token"`
	TLSSkipVerify       types.Bool   `tfsdk:"tls_skip_verify"`
}

// checkUnknowns validates that no field is unknown during configuration
func (pd *providerData) checkUnknowns() diag.Diagnostics {
	var diags diag.Diagnostics
	if pd.Host.IsUnknown() {
		// Cannot connect to client with an unknown value
		diags = append(diags,
			diag.NewErrorDiagnostic(
				"Unknown host name",
				"Cannot use an unknown value as host",
			),
		)
	}

	if pd.StaticToken.IsUnknown() {
		diags = append(diags,
			diag.NewErrorDiagnostic(
				"Unknown static token",
				"Cannot use an unknown value as static token",
			),
		)
	}

	if pd.ServiceAccountID.IsUnknown() {
		diags = append(diags,
			diag.NewErrorDiagnostic(
				"Unknown service account ID",
				"Cannot use an unknown value as service account ID",
			),
		)
	}

	if pd.ServiceAccountToken.IsUnknown() {
		diags = append(diags,
			diag.NewErrorDiagnostic(
				"Unknown service account token",
				"Cannot use an unknown value as service account token",
			),
		)
	}

	return diags
}

func (p *phobosProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data providerData

	diags := req.Config.Get(ctx, &data)
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	// No field in the provider can be unknown
	diags = data.checkUnknowns()
	if diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}

	pClient, err := newPhobosClient(ctx, &data)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error configuring the Phobos client",
			fmt.Sprintf("Error configuring the Phobos client, this is an error in the provider.\n%s\n", err),
		)
		return
	}

	p.client = pClient
	p.configured = true

	// Make the Phobos client available during DataSource and Resource
	// type Configure methods.
	resp.DataSourceData = pClient
	resp.ResourceData = pClient

	tflog.Info(ctx, "Configured Phobos client", map[string]any{"success": true})
}

func (p *phobosProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewOrganizationResource,
		NewProjectResource,
		NewEnvironmentResource,
		NewServiceAccountResource,
		NewMembershipResource,
		NewAgentResource,
		NewAgentServiceAccountAssignmentResource,
		NewProjectVariableResource,
		NewVCSProviderResource,
		NewPipelineTemplateResource,
		NewReleaseLifecycleResource,
		NewApprovalRuleResource,
		NewEnvironmentRuleResource,
		NewPipelineScheduleResource,
		NewPluginResource,
	}
}

func (p *phobosProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{}
}

func newPhobosClient(ctx context.Context, pd *providerData) (*client.Client, error) {
	host := pd.Host.ValueString()
	if host == "" {
		host = os.Getenv("PHOBOS_ENDPOINT")
	}

	if host == "" {
		return nil, fmt.Errorf("host cannot be an empty string")
	}

	// Prepend scheme if not already present, then validate.
	if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		host = scheme + host
	}

	if _, err := url.ParseRequestURI(host); err != nil {
		return nil, fmt.Errorf("invalid host URL %q: %w", host, err)
	}

	// Build the TokenConfig from provider data. Env vars (PHOBOS_STATIC_TOKEN,
	// PHOBOS_SERVICE_ACCOUNT_ID, etc.) are loaded automatically by TokenConfig.Resolve.
	tokenCfg := &token.Config{
		StaticToken: getTFTokenForHost(host), // TF_TOKEN_<host> is lowest priority.
	}

	// Provider config values seed the struct; env vars override in Resolve.
	if v := pd.StaticToken.ValueString(); v != "" {
		tokenCfg.StaticToken = v
	}

	if v := pd.ServiceAccountID.ValueString(); v != "" {
		tokenCfg.ServiceAccountID = v
	}

	if v := pd.ServiceAccountToken.ValueString(); v != "" {
		tokenCfg.ServiceAccountToken = v
	}

	userAgent := client.BuildUserAgent("terraform-provider-phobos", Version)
	tlsSkipVerify := pd.TLSSkipVerify.ValueBool()
	logger := &tflogAdapter{ctx: ctx}

	// Resolve the token.
	resolver, err := tokenCfg.Resolve(ctx, host, nil,
		token.WithTLSSkipVerify(tlsSkipVerify),
		token.WithLogger(logger),
		token.WithUserAgent(userAgent),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve authentication: %w", err)
	}

	// Create the gRPC client.
	grpcClient, err := client.New(ctx, &client.Config{
		HTTPEndpoint:  host,
		TokenGetter:   resolver,
		TLSSkipVerify: tlsSkipVerify,
		UserAgent:     userAgent,
		Logger:        logger,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create gRPC client: %w", err)
	}

	return grpcClient, nil
}

func getTFTokenForHost(host string) string {
	if host == "" {
		// undefined host doesn't have a token
		return ""
	}

	uri, err := url.Parse(host)
	if err != nil {
		// can't provide a token if host can't be parsed
		return ""
	}

	hostname, err := svchost.ForComparison(uri.Host)
	if err != nil {
		// return an empty string if we can't compare
		return ""
	}

	return tfTokenEnvironmentVariables()[hostname]
}

// tfTokenEnvironmentVariables returns a map of valid hostnames and their token based on the `TF_TOKEN_` prefixed environment variables.
// This was copied from github.com/hashicorp/terraform-provider-tfe/tfe/credentials.go:collectCredentialsFromEnv with a license of MPL-2.0
func tfTokenEnvironmentVariables() map[svchost.Hostname]string {
	const prefix = "TF_TOKEN_"

	ret := make(map[svchost.Hostname]string)
	for _, ev := range os.Environ() {
		eqIdx := strings.Index(ev, "=")
		if eqIdx < 0 {
			continue
		}
		name := ev[:eqIdx]
		value := ev[eqIdx+1:]
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rawHost := name[len(prefix):]

		// We accept double underscores in place of hyphens because hyphens are not valid
		// identifiers in most shells and are therefore hard to set.
		// This is unambiguous with replacing single underscores below because
		// hyphens are not allowed at the beginning or end of a label and therefore
		// odd numbers of underscores will not appear together in a valid variable name.
		rawHost = strings.ReplaceAll(rawHost, "__", "-")

		// We accept underscores in place of dots because dots are not valid
		// identifiers in most shells and are therefore hard to set.
		// Underscores are not valid in hostnames, so this is unambiguous for
		// valid hostnames.
		rawHost = strings.ReplaceAll(rawHost, "_", ".")

		// Because environment variables are often set indirectly by OS
		// libraries that might interfere with how they are encoded, we'll
		// be tolerant of them being given either directly as UTF-8 IDNs
		// or in Punycode form, normalizing to Punycode form here because
		// that is what the Terraform credentials helper protocol will
		// use in its requests.
		//
		// Using ForDisplay first here makes this more liberal than Terraform
		// itself would usually be in that it will tolerate pre-punycoded
		// hostnames that Terraform normally rejects in other contexts in order
		// to ensure stored hostnames are human-readable.
		dispHost := svchost.ForDisplay(rawHost)
		hostname, err := svchost.ForComparison(dispHost)
		if err != nil {
			// Ignore invalid hostnames
			continue
		}

		ret[hostname] = value
	}

	return ret
}
