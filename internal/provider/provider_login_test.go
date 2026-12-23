package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
)

// testServiceAccountTokenEnvVar names an OIDC token for TestProviderServiceAccountLogin.
const testServiceAccountTokenEnvVar = "PHOBOS_TEST_SERVICE_ACCOUNT_TOKEN"

// TestProviderServiceAccountLogin checks that the provider logs in as a service account with
// service_account_id and service_account_token. The test creates a service account that trusts
// the token's issuer and subject, makes it an owner of a new organization, and creates a project
// there through a second provider that logs in as the service account.
//
// It needs an OIDC token from an issuer the Phobos API can reach: set
// PHOBOS_TEST_SERVICE_ACCOUNT_TOKEN, for example to a GitLab CI ID token. A token Phobos issues
// itself does not work against a local instance in a container: Phobos fetches the discovery
// document from the token's issuer, http://localhost:<port>, which inside the container is not
// the API.
func TestProviderServiceAccountLogin(t *testing.T) {
	token := os.Getenv(testServiceAccountTokenEnvVar)
	if token == "" {
		t.Skipf("set %s to an OIDC token from an issuer the Phobos API can reach", testServiceAccountTokenEnvVar)
	}
	issuer, subject, err := testTokenIssuerAndSubject(token)
	if err != nil {
		t.Fatalf("reading %s: %v", testServiceAccountTokenEnvVar, err)
	}

	orgName := "fix-sa-login-org"
	saName := "fix-sa-login"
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

	// The service account is named by its PRN, which is known at plan, so the second provider
	// can be configured before the service account exists in the state.
	loggedIn := base + fmt.Sprintf(`
provider "phobos" {
	alias                 = "sa"
	service_account_id    = %q
	service_account_token = %q
}

resource "phobos_project" "by_sa" {
	provider        = phobos.sa
	name            = "fix-sa-login-project"
	organization_id = phobos_organization.org.id
	depends_on      = [phobos_membership.login]
}
`, prnutil.TypeServiceAccount.Build(orgName, saName), token)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// The service account and its owner membership, created with the default login.
			{
				Config: base,
				Check:  resource.TestCheckResourceAttrSet("phobos_membership.login", "id"),
			},

			// A project created by the provider logged in as the service account.
			{
				Config: loggedIn,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("phobos_project.by_sa", "id"),
					resource.TestCheckResourceAttr("phobos_project.by_sa", "name", "fix-sa-login-project"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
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
