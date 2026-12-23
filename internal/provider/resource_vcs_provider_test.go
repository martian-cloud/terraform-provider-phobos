package provider

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

const (
	// testVCSHostEnvVar and testVCSTokenEnvVar name a GitLab host and an access token that the
	// Phobos API can reach. Without them the ACCESS_TOKEN test is skipped, because Phobos checks
	// the token against the host on create.
	testVCSHostEnvVar  = "PHOBOS_TEST_VCS_HOST"
	testVCSTokenEnvVar = "PHOBOS_TEST_VCS_TOKEN"
)

// vcsProviderWriteOnly lists the attributes Phobos never returns, so an import cannot set them.
var vcsProviderWriteOnly = []string{"personal_access_token", "oauth_client_id", "oauth_client_secret", "oauth_authorization_url"}

// TestVCSProvider tests an OAUTH VCS provider of an organization, which Phobos creates without
// contacting the VCS host.
func TestVCSProvider(t *testing.T) {
	var id string
	orgName := "tpc-vcs-org"
	name := "tpc-vcs"
	addr := "phobos_vcs_provider.vcs"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create with the defaults for the URL.
			{
				Config: testVCSProviderOAuthConfiguration(orgName, name, "phobos_organization.org.id", `
	description         = "a test VCS provider"
	oauth_client_id     = "client-id"
	oauth_client_secret = "client-secret"
	extra_oauth_scopes  = ["read_user", "api"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", name),
					resource.TestCheckResourceAttr(addr, "description", "a test VCS provider"),
					resource.TestCheckResourceAttr(addr, "type", "GITLAB"),
					resource.TestCheckResourceAttr(addr, "auth_type", "OAUTH"),
					resource.TestCheckResourceAttr(addr, "url", "https://gitlab.com"),
					resource.TestCheckResourceAttr(addr, "extra_oauth_scopes.#", "2"),
					resource.TestCheckTypeSetElemAttr(addr, "extra_oauth_scopes.*", "api"),
					resource.TestCheckTypeSetElemAttr(addr, "extra_oauth_scopes.*", "read_user"),
					resource.TestCheckResourceAttrPair(addr, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(addr, "project_id"),
					resource.TestCheckResourceAttrSet(addr, "created_by"),
					// Returned only by the create call.
					resource.TestCheckResourceAttrSet(addr, "oauth_authorization_url"),
					testCaptureAttr(addr, "id", &id),
				),
			},

			// Import the state by ID, then by PRN. The write-only attributes cannot be read back.
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: vcsProviderWriteOnly,
			},
			{
				ResourceName:            addr,
				ImportStateId:           "prn:vcs_provider:" + orgName + "/" + name,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: vcsProviderWriteOnly,
			},

			// Update the description, the client secret and the scopes, and switch organization_id
			// to the organization's PRN: all in place.
			{
				Config: testVCSProviderOAuthConfiguration(orgName, name, `"prn:organization:`+orgName+`"`, `
	description         = "an updated test VCS provider"
	oauth_client_id     = "client-id"
	oauth_client_secret = "updated-client-secret"
	extra_oauth_scopes  = ["read_repository"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", "an updated test VCS provider"),
					resource.TestCheckResourceAttr(addr, "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr(addr, "extra_oauth_scopes.#", "1"),
					resource.TestCheckTypeSetElemAttr(addr, "extra_oauth_scopes.*", "read_repository"),
					resource.TestCheckResourceAttrSet(addr, "oauth_authorization_url"),
				),
			},

			// Remove the description and the scopes: both are cleared in place.
			{
				Config: testVCSProviderOAuthConfiguration(orgName, name, "phobos_organization.org.id", `
	oauth_client_id     = "client-id"
	oauth_client_secret = "updated-client-secret"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "extra_oauth_scopes.#", "0"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestVCSProviderProject tests a GITHUB OAUTH VCS provider of a project, with a custom URL,
// and moving it to the organization, which replaces it.
func TestVCSProviderProject(t *testing.T) {
	var id string
	orgName := "tpc-vcsp-org"
	projectName := "tpc-vcsp-project"
	name := "tpc-vcsp"
	addr := "phobos_vcs_provider.vcs"
	oauth := `
	oauth_client_id     = "client-id"
	oauth_client_secret = "client-secret"
	url                 = "https://github.example.com"`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testVCSProviderProjectConfiguration(orgName, projectName, name, "project_id = phobos_project.p.id", oauth),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "type", "GITHUB"),
					resource.TestCheckResourceAttr(addr, "url", "https://github.example.com"),
					resource.TestCheckResourceAttrPair(addr, "project_id", "phobos_project.p", "id"),
					resource.TestCheckNoResourceAttr(addr, "organization_id"),
					resource.TestCheckResourceAttr(addr, "extra_oauth_scopes.#", "0"),
					testCaptureAttr(addr, "id", &id),
				),
			},
			{
				ResourceName:            addr,
				ImportStateId:           "prn:vcs_provider:" + orgName + "/" + projectName + "/" + name,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: vcsProviderWriteOnly,
			},
			// Switch project_id to the project's PRN: in place.
			{
				Config: testVCSProviderProjectConfiguration(orgName, projectName, name,
					`project_id = "prn:project:`+orgName+`/`+projectName+`"`, oauth),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "project_id", "prn:project:"+orgName+"/"+projectName),
				),
			},
			// Move it to the organization: a replacement.
			{
				Config: testVCSProviderProjectConfiguration(orgName, projectName, name,
					"organization_id = phobos_organization.org.id", oauth),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					resource.TestCheckResourceAttrPair(addr, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(addr, "project_id"),
				),
			},
		},
	})
}

// TestVCSProviderAccessToken tests an ACCESS_TOKEN VCS provider. Phobos checks the token
// against the VCS host on create and on a token change, so the test needs a real GitLab host
// and token: set PHOBOS_TEST_VCS_HOST (for example https://gitlab.com) and PHOBOS_TEST_VCS_TOKEN.
func TestVCSProviderAccessToken(t *testing.T) {
	host, token := os.Getenv(testVCSHostEnvVar), os.Getenv(testVCSTokenEnvVar)
	if host == "" || token == "" {
		t.Skipf("set %s and %s to run this test against a GitLab host the Phobos API can reach",
			testVCSHostEnvVar, testVCSTokenEnvVar)
	}

	var id string
	orgName := "tpc-vcst-org"
	addr := "phobos_vcs_provider.vcs"
	config := func(description string) string {
		return fmt.Sprintf(`
%s

resource "phobos_vcs_provider" "vcs" {
	name                  = "tpc-vcst"
	description           = "%s"
	organization_id       = phobos_organization.org.id
	type                  = "GITLAB"
	auth_type             = "ACCESS_TOKEN"
	url                   = "%s"
	personal_access_token = "%s"
}
`, createOrganization(orgName, "a test organization"), description, host, token)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("a test VCS provider"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "auth_type", "ACCESS_TOKEN"),
					resource.TestCheckResourceAttr(addr, "oauth_authorization_url", ""),
					testCaptureAttr(addr, "id", &id),
				),
			},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: vcsProviderWriteOnly,
			},
			{
				Config: config("an updated test VCS provider"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", "an updated test VCS provider"),
				),
			},
		},
	})
}

func testVCSProviderOAuthConfiguration(orgName, name, organizationID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_vcs_provider" "vcs" {
	name            = "%s"
	organization_id = %s
	type            = "GITLAB"
	auth_type       = "OAUTH"
	%s
}
`, createOrganization(orgName, "a test organization"), name, organizationID, extra)
}

func testVCSProviderProjectConfiguration(orgName, projectName, name, owner, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_vcs_provider" "vcs" {
	name      = "%s"
	%s
	type      = "GITHUB"
	auth_type = "OAUTH"
	%s
}
`, createOrganization(orgName, "a test organization"), projectName, name, owner, extra)
}

func TestValidateVCSProvider(t *testing.T) {
	s := types.StringValue
	null, unknown := types.StringNull(), types.StringUnknown()
	scopes := func(n int) types.Set {
		v := make([]attr.Value, n)
		for i := range v {
			v[i] = types.StringValue(fmt.Sprintf("scope%d", i))
		}
		return types.SetValueMust(types.StringType, v)
	}
	oauth := func() VCSProviderModel {
		return VCSProviderModel{
			Name: s("vcs"), Description: s(""), OrganizationID: s("org"), ProjectID: null,
			Type: s("GITLAB"), AuthType: s("OAUTH"), URL: null, PersonalAccessToken: null,
			OAuthClientID: s("id"), OAuthClientSecret: s("secret"), ExtraOAuthScopes: scopes(0),
		}
	}
	accessToken := func() VCSProviderModel {
		m := oauth()
		m.AuthType, m.OAuthClientID, m.OAuthClientSecret, m.PersonalAccessToken = s("ACCESS_TOKEN"), null, null, s("token")
		return m
	}
	with := func(m VCSProviderModel, f func(*VCSProviderModel)) VCSProviderModel { f(&m); return m }

	for _, tc := range []struct {
		name   string
		config VCSProviderModel
		want   []string // attribute paths with an error
	}{
		{"oauth", oauth(), nil},
		{"access token", accessToken(), nil},
		{"project owner", with(oauth(), func(m *VCSProviderModel) { m.OrganizationID, m.ProjectID = null, s("p") }), nil},
		{"unknown owner counts as set", with(oauth(), func(m *VCSProviderModel) { m.OrganizationID = unknown }), nil},
		{"both owners", with(oauth(), func(m *VCSProviderModel) { m.ProjectID = s("p") }), []string{"organization_id"}},
		{"no owner", with(oauth(), func(m *VCSProviderModel) { m.OrganizationID = null }), []string{"organization_id"}},
		{"invalid name", with(oauth(), func(m *VCSProviderModel) { m.Name = s("My VCS") }), []string{"name"}},
		{"description of 101 characters", with(oauth(), func(m *VCSProviderModel) { m.Description = s(strings.Repeat("d", 101)) }), []string{"description"}},
		{"invalid type", with(oauth(), func(m *VCSProviderModel) { m.Type = s("gitlab") }), []string{"type"}},
		{"invalid auth type", with(oauth(), func(m *VCSProviderModel) { m.AuthType = s("PASSWORD") }), []string{"auth_type"}},
		{"url", with(oauth(), func(m *VCSProviderModel) { m.URL = s("https://gitlab.example.com/sub") }), nil},
		{"url with a trailing slash", with(oauth(), func(m *VCSProviderModel) { m.URL = s("https://gitlab.example.com/") }), []string{"url"}},
		{"url without a scheme", with(oauth(), func(m *VCSProviderModel) { m.URL = s("gitlab.example.com") }), []string{"url"}},
		{"oauth without a secret", with(oauth(), func(m *VCSProviderModel) { m.OAuthClientSecret = null }), []string{"oauth_client_id"}},
		{"oauth with an unknown secret", with(oauth(), func(m *VCSProviderModel) { m.OAuthClientSecret = unknown }), nil},
		{"oauth with a token", with(oauth(), func(m *VCSProviderModel) { m.PersonalAccessToken = s("t") }), []string{"personal_access_token"}},
		{"oauth with 40 scopes", with(oauth(), func(m *VCSProviderModel) { m.ExtraOAuthScopes = scopes(40) }), nil},
		{"oauth with 41 scopes", with(oauth(), func(m *VCSProviderModel) { m.ExtraOAuthScopes = scopes(41) }), []string{"extra_oauth_scopes"}},
		{"access token without a token", with(accessToken(), func(m *VCSProviderModel) { m.PersonalAccessToken = null }), []string{"personal_access_token"}},
		{"access token with a client", with(accessToken(), func(m *VCSProviderModel) { m.OAuthClientID = s("id") }), []string{"oauth_client_id"}},
		{"access token with scopes", with(accessToken(), func(m *VCSProviderModel) { m.ExtraOAuthScopes = scopes(1) }), []string{"extra_oauth_scopes"}},
		{"access token with unknown scopes", with(accessToken(), func(m *VCSProviderModel) { m.ExtraOAuthScopes = types.SetUnknown(types.StringType) }), nil},
		{"unknown auth type skips the auth rules", with(oauth(), func(m *VCSProviderModel) {
			m.AuthType, m.PersonalAccessToken = unknown, s("t")
		}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, e := range validateVCSProvider(tc.config) {
				got = append(got, e.path.String())
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("errors on %v, want %v", got, tc.want)
			}
		})
	}
}
