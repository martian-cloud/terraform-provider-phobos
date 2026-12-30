package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
)

var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"phobos": providerserver.NewProtocol6WithError(New()),
}

// TestProvider is a very simple preliminary test to connect to a provider.
func TestProvider(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testSharedProviderConfiguration(),
				Check:  resource.ComposeAggregateTestCheckFunc(
				// No check to do here.
				),
			},
		},
	})
}

// Provider configuration (used by several tests) uses environment variables:
//
//	PHOBOS_ENDPOINT
//	PHOBOS_STATIC_TOKEN
func testSharedProviderConfiguration() string {
	return `
provider "phobos" {
}
	`
}

// testServiceAccountTokenEnvVar names an OIDC token for TestProviderServiceAccountLogin.
const testServiceAccountTokenEnvVar = "PHOBOS_TEST_SERVICE_ACCOUNT_TOKEN"

// TestProviderServiceAccountLogin checks that the provider logs in as a service account with
// service_account_id and service_account_token. The test creates a service account that trusts
// the token's issuer and subject, makes it an owner of a new organization, and creates a project
// there with the provider's client logged in as the service account.
//
// It needs an OIDC token from an issuer the Phobos API can reach: set
// PHOBOS_TEST_SERVICE_ACCOUNT_TOKEN. A token Phobos issued itself works when the API can reach its
// own URL, as in CI and with the local all-in-one container started on matching ports.
func TestProviderServiceAccountLogin(t *testing.T) {
	token := os.Getenv(testServiceAccountTokenEnvVar)
	if token == "" {
		t.Skipf("set %s to an OIDC token from an issuer the Phobos API can reach", testServiceAccountTokenEnvVar)
	}
	issuer, subject, err := testTokenIssuerAndSubject(token)
	if err != nil {
		t.Fatalf("reading %s: %v", testServiceAccountTokenEnvVar, err)
	}

	orgName := "test-provider-login-org"
	saName := "test-provider-login-sa"
	base := fmt.Sprintf(`
%s

resource "phobos_service_account" "login" {
	name            = "%s"
	organization_id = phobos_organization.org.id
	oidc_trust_policies = [{
		issuer       = %q
		bound_claims = { sub = %q }
	}]
}

resource "phobos_membership" "login" {
	service_account_id = phobos_service_account.login.id
	role_id            = "prn:role:owner"
	organization_id    = phobos_organization.org.id
}
`, createOrganization(orgName, "a test organization"), saName, issuer, subject)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// The service account and its owner membership, created with the default login.
			{
				Config: base,
				Check:  resource.TestCheckResourceAttrSet("phobos_membership.login", "id"),
			},

			// The provider's client, logged in as the service account, creates a project. The client
			// is built as the provider's Configure builds it. A second, aliased provider block is not
			// used: the in-process test harness serves both blocks from one provider instance.
			{
				Config: base,
				Check: func(*terraform.State) error {
					return testServiceAccountCreatesProject(
						prnutil.TypeServiceAccount.Build(orgName, saName), token, orgName, "test-provider-login-project")
				},
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// testServiceAccountCreatesProject logs in as a service account the way the provider does and
// creates a project in an organization. The organization's destroy removes the project.
func testServiceAccountCreatesProject(serviceAccountID, serviceAccountToken, orgName, projectName string) error {
	ctx := context.Background()
	c, err := newPhobosClient(ctx, &providerData{
		ServiceAccountID:    types.StringValue(serviceAccountID),
		ServiceAccountToken: types.StringValue(serviceAccountToken),
	})
	if err != nil {
		return fmt.Errorf("logging in as %s: %w", serviceAccountID, err)
	}
	if _, err := c.ProjectsClient.CreateProject(ctx, &pb.CreateProjectRequest{
		Name:  projectName,
		OrgId: prnutil.TypeOrganization.Build(orgName),
	}); err != nil {
		return fmt.Errorf("creating a project as %s: %w", serviceAccountID, err)
	}
	return nil
}

// testTokenIssuerAndSubject returns the iss and sub claims of a JWT, without verifying it.
func testTokenIssuerAndSubject(token string) (string, string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", "", fmt.Errorf("not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", fmt.Errorf("decoding the payload: %w", err)
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", "", fmt.Errorf("parsing the claims: %w", err)
	}
	if claims.Issuer == "" || claims.Subject == "" {
		return "", "", fmt.Errorf("the token has no iss or no sub claim")
	}
	return claims.Issuer, claims.Subject, nil
}
