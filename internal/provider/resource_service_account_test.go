package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestServiceAccount(t *testing.T) {
	const addr = "phobos_service_account.sa"
	var id string
	orgName := "test-service-account-org"
	projectName := "test-service-account-project"
	createName := "test-service-account"
	createDescription := "this is test-service-account, a test service account"
	updatedDescription := "this is an updated description for test-service-account, a test service account"
	stringPolicy := `{
		issuer       = "https://issuer.example.com/"
		bound_claims = { sub = "some-subject" }
	}`
	globPolicy := `{
		issuer            = "https://gitlab.example.com"
		bound_claims      = { sub = "project_path:my-group/*", aud = "phobos" }
		bound_claims_type = "GLOB"
	}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back an organization service account; bound_claims_type defaults to STRING.
			{
				Config: testServiceAccountConfiguration(orgName, projectName, createName,
					`description     = "`+createDescription+`"
	organization_id = phobos_organization.org.id`, stringPolicy),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", createName),
					resource.TestCheckResourceAttr(addr, "description", createDescription),
					resource.TestCheckResourceAttrPair(addr, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(addr, "project_id"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.#", "1"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.0.issuer", "https://issuer.example.com/"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.0.bound_claims.sub", "some-subject"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.0.bound_claims_type", "STRING"),
					resource.TestCheckResourceAttrSet(addr, "id"),
					testCaptureAttr(addr, "id", &id),
				),
			},

			// Import the state by ID, then by PRN.
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      addr,
				ImportStateId:     "prn:service_account:" + orgName + "/" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update the description, add a GLOB policy, and switch organization_id to the
			// organization's PRN: the service account is updated in place.
			{
				Config: testServiceAccountConfiguration(orgName, projectName, createName,
					`description     = "`+updatedDescription+`"
	organization_id = "prn:organization:`+orgName+`"`, stringPolicy+", "+globPolicy),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", updatedDescription),
					resource.TestCheckResourceAttr(addr, "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.#", "2"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.1.bound_claims_type", "GLOB"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.1.bound_claims.%", "2"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.1.bound_claims.sub", "project_path:my-group/*"),
				),
			},

			// Remove the description and the GLOB policy: both are cleared in place.
			{
				Config: testServiceAccountConfiguration(orgName, projectName, createName,
					`organization_id = phobos_organization.org.id`, stringPolicy),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.#", "1"),
					resource.TestCheckResourceAttr(addr, "oidc_trust_policies.0.bound_claims_type", "STRING"),
				),
			},

			// Move the service account to the project: the scope changes, so it is replaced.
			{
				Config: testServiceAccountConfiguration(orgName, projectName, createName,
					`project_id = phobos_project.p.id`, stringPolicy),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					resource.TestCheckNoResourceAttr(addr, "organization_id"),
					resource.TestCheckResourceAttrPair(addr, "project_id", "phobos_project.p", "id"),
				),
			},

			// Import the project service account by PRN.
			{
				ResourceName:      addr,
				ImportStateId:     "prn:service_account:" + orgName + "/" + projectName + "/" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestServiceAccountGlobal creates a global service account, which needs an administrator with
// admin mode active, as the test token is.
func TestServiceAccountGlobal(t *testing.T) {
	const addr = "phobos_service_account.global"
	name := "test-global-service-account"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "phobos_service_account" "global" {
	name                = "%s"
	oidc_trust_policies = [{ issuer = "https://issuer.example.com", bound_claims = { sub = "s" } }]
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "organization_id"),
					resource.TestCheckNoResourceAttr(addr, "project_id"),
					resource.TestCheckResourceAttr(addr, "description", ""),
				),
			},
			{
				ResourceName:      addr,
				ImportStateId:     "prn:service_account:" + name,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestServiceAccountInvalidFailsAtPlan checks that rules Phobos enforces at apply fail the plan.
func TestServiceAccountInvalidFailsAtPlan(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "phobos_service_account" "bad" {
	name                = "test-service-account-plan"
	organization_id     = "prn:organization:test-service-account-plan-org"
	project_id          = "prn:project:test-service-account-plan-org/p"
	oidc_trust_policies = [{ issuer = "not a url", bound_claims = { sub = "*" }, bound_claims_type = "GLOB" }]
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)Conflicting scope.*Invalid OIDC trust policy`),
		}},
	})
}

// TestServiceAccountValidateConfig checks the plan-time rules; a value unknown until apply is
// not checked.
func TestServiceAccountValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &serviceAccountResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	listType := objType.AttributeTypes["oidc_trust_policies"].(tftypes.List)
	policyType := listType.ElementType.(tftypes.Object)
	claimsType := policyType.AttributeTypes["bound_claims"]

	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	nullStr := tftypes.NewValue(tftypes.String, nil)
	unknownStr := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	claims := func(kv ...string) tftypes.Value {
		m := map[string]tftypes.Value{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = str(kv[i+1])
		}
		return tftypes.NewValue(claimsType, m)
	}
	policy := func(issuer, boundClaims, boundClaimsType tftypes.Value) tftypes.Value {
		return tftypes.NewValue(policyType, map[string]tftypes.Value{
			"issuer": issuer, "bound_claims": boundClaims, "bound_claims_type": boundClaimsType,
		})
	}
	list := func(p ...tftypes.Value) tftypes.Value { return tftypes.NewValue(listType, p) }
	good := policy(str("https://issuer.example.com"), claims("sub", "s"), nullStr)
	many := make([]tftypes.Value, maximumTrustPolicies+1)
	for i := range many {
		many[i] = good
	}

	for _, tc := range []struct {
		name            string
		org, project    tftypes.Value
		policies        tftypes.Value
		wantError       bool
		wantErrorDetail string
	}{
		{"organization scope", str("o"), nullStr, list(good), false, ""},
		{"project scope", nullStr, str("p"), list(good), false, ""},
		{"global scope", nullStr, nullStr, list(good), false, ""},
		{"both scopes", str("o"), str("p"), list(good), true, "Only one of organization_id and project_id"},
		{"organization unknown, project set", unknownStr, str("p"), list(good), false, ""},
		{"no policy", str("o"), nullStr, list(), true, "at least one OIDC trust policy"},
		{"too many policies", str("o"), nullStr, list(many...), true, "at most 10"},
		{"policies unknown", str("o"), nullStr, tftypes.NewValue(listType, tftypes.UnknownValue), false, ""},
		{"empty issuer", str("o"), nullStr, list(policy(str(""), claims("sub", "s"), nullStr)), true, "issuer URL is required"},
		{"invalid issuer", str("o"), nullStr, list(policy(str("issuer"), claims("sub", "s"), nullStr)), true, "not a valid issuer URL"},
		{"unknown issuer", str("o"), nullStr, list(policy(unknownStr, claims("sub", "s"), nullStr)), false, ""},
		{"no claim", str("o"), nullStr, list(policy(str("https://i"), claims(), nullStr)), true, "at least one bound claim"},
		{"unknown claims", str("o"), nullStr, list(policy(str("https://i"), tftypes.NewValue(claimsType, tftypes.UnknownValue), nullStr)), false, ""},
		{"bad claims type left to its validator", str("o"), nullStr, list(policy(str("https://i"), claims("sub", "s"), str("REGEX"))), false, ""},
		{"glob wildcard only", str("o"), nullStr, list(policy(str("https://i"), claims("sub", "*"), str("GLOB"))), true, "only the wildcard"},
		{"glob with a wildcard", str("o"), nullStr, list(policy(str("https://i"), claims("sub", "a/*"), str("GLOB"))), false, ""},
		{"string wildcard only", str("o"), nullStr, list(policy(str("https://i"), claims("sub", "*"), str("STRING"))), false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["name"] = str("sa")
			vals["organization_id"] = tc.org
			vals["project_id"] = tc.project
			vals["oidc_trust_policies"] = tc.policies
			req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
			resp := &fwresource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, req, resp)
			if got := resp.Diagnostics.HasError(); got != tc.wantError {
				t.Fatalf("HasError = %v, want %v: %v", got, tc.wantError, resp.Diagnostics)
			}
			if tc.wantError && !regexp.MustCompile(regexp.QuoteMeta(tc.wantErrorDetail)).MatchString(fmt.Sprint(resp.Diagnostics)) {
				t.Fatalf("diagnostics %v do not mention %q", resp.Diagnostics, tc.wantErrorDetail)
			}
		})
	}
}

func testServiceAccountConfiguration(orgName, projectName, name, extra, policies string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_service_account" "sa" {
	name = "%s"
	%s
	oidc_trust_policies = [%s]
}
`, createOrganization(orgName, "a test organization"), projectName, name, extra, policies)
}

// testPrincipalServiceAccount returns an organization service account, for tests that need one
// as a principal. Refer to it by testPrincipalPRN, which depends on the resource, so the
// service account exists before the object that names it.
func testPrincipalServiceAccount(name string) string {
	return fmt.Sprintf(`
resource "phobos_service_account" "principal" {
	name            = "%s"
	organization_id = phobos_organization.org.id
	oidc_trust_policies = [{
		issuer       = "https://issuer.example.com"
		bound_claims = { sub = "principal" }
	}]
}
`, name)
}

// testPrincipalPRN is the PRN of testPrincipalServiceAccount, as a Terraform expression.
const testPrincipalPRN = `"prn:service_account:${phobos_organization.org.name}/${phobos_service_account.principal.name}"`
