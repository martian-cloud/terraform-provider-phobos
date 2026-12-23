package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
)

func TestEnvironmentRule(t *testing.T) {
	var id string
	orgName := "tpb-environment-rule-org"
	saName := "tpb-deployer"
	saPRN := prnutil.TypeServiceAccount.Build(orgName, saName)
	resourceName := "phobos_environment_rule.r"
	orgPRN := `"prn:organization:` + orgName + `"`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create an organization rule that allows one user and one role.
			{
				Config: testEnvironmentRuleConfiguration(orgName, saName, "phobos_organization.org.id", "production", `
	user_ids = ["prn:user:martian"]
	role_ids = ["prn:role:release_manager"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckResourceAttr(resourceName, "environment_name", "production"),
					resource.TestCheckResourceAttrPair(resourceName, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(resourceName, "project_id"),
					resource.TestCheckTypeSetElemAttr(resourceName, "user_ids.*", "prn:user:martian"),
					resource.TestCheckTypeSetElemAttr(resourceName, "role_ids.*", "prn:role:release_manager"),
					resource.TestCheckResourceAttr(resourceName, "team_ids.#", "0"),
					resource.TestCheckResourceAttr(resourceName, "service_account_ids.#", "0"),
					resource.TestCheckResourceAttr(resourceName, "release_lifecycle_ids.#", "0"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},

			// Import the state by ID, then by PRN. The import reads user_ids and role_ids back
			// as Global IDs, while the configuration uses PRNs.
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_ids", "role_ids"},
			},
			{
				ResourceName: resourceName,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return prnutil.TypeEnvironmentRule.Build(orgName, id), nil
				},
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_ids", "role_ids"},
			},

			// Remove the user and the role (removing them clears them), add a service account,
			// and switch organization_id to the PRN: updated in place.
			{
				Config: testEnvironmentRuleConfiguration(orgName, saName, orgPRN, "production", `
	service_account_ids = [`+testPrincipalPRN+`]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr(resourceName, "user_ids.#", "0"),
					resource.TestCheckResourceAttr(resourceName, "role_ids.#", "0"),
					resource.TestCheckTypeSetElemAttr(resourceName, "service_account_ids.*", saPRN),
				),
			},

			// A rule that allows nobody is refused at plan.
			{
				Config:      testEnvironmentRuleConfiguration(orgName, saName, orgPRN, "production", ""),
				ExpectError: regexp.MustCompile(`Environment protection rule allows nobody`),
			},

			// Another environment name: replaced.
			{
				Config: testEnvironmentRuleConfiguration(orgName, saName, orgPRN, "staging", `
	service_account_ids = [`+testPrincipalPRN+`]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "environment_name", "staging"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

func TestEnvironmentRuleInProject(t *testing.T) {
	var id string
	orgName := "tpb-environment-rule-project-org"
	resourceName := "phobos_environment_rule.r"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testEnvironmentRuleInProjectConfiguration(orgName, "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.p", "id"),
					resource.TestCheckNoResourceAttr(resourceName, "organization_id"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},
			{
				ResourceName: resourceName,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return prnutil.TypeEnvironmentRule.Build(orgName, "p", id), nil
				},
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"role_ids"},
			},
			// The project's PRN instead of its ID: updated in place.
			{
				Config: testEnvironmentRuleInProjectConfiguration(orgName, `"prn:project:`+orgName+`/p"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "project_id", "prn:project:"+orgName+"/p"),
				),
			},
			// Another project: replaced.
			{
				Config: testEnvironmentRuleInProjectConfiguration(orgName, "phobos_project.other.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(resourceName, "id", &id),
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.other", "id"),
				),
			},
		},
	})
}

func testEnvironmentRuleConfiguration(orgName, saName, organizationID, environmentName, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_environment_rule" "r" {
	organization_id  = %s
	environment_name = "%s"
	%s
}
%s
`, createOrganization(orgName, "a test organization"), organizationID, environmentName, extra,
		testPrincipalServiceAccount(saName))
}

func testEnvironmentRuleInProjectConfiguration(orgName, projectID string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "p"
	organization_id = phobos_organization.org.id
}

resource "phobos_project" "other" {
	name            = "other"
	organization_id = phobos_organization.org.id
}

resource "phobos_environment_rule" "r" {
	project_id       = %s
	environment_name = "production"
	role_ids         = ["prn:role:owner"]
}
`, createOrganization(orgName, "a test organization"), projectID)
}

// TestEnvironmentRuleValidateConfig checks the scope, environment name and "allows somebody"
// rules at plan time. Values unknown until apply are not checked.
func TestEnvironmentRuleValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &environmentRuleResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	setType := tftypes.Set{ElementType: tftypes.String}
	set := func(v ...string) tftypes.Value {
		elems := make([]tftypes.Value, len(v))
		for i, s := range v {
			elems[i] = tftypes.NewValue(tftypes.String, s)
		}
		return tftypes.NewValue(setType, elems)
	}
	unknownString := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	unknownSet := tftypes.NewValue(setType, tftypes.UnknownValue)

	for _, tc := range []struct {
		name     string
		fields   map[string]any
		wantAttr string // "" for no error
	}{
		{"organization rule", map[string]any{"organization_id": "o", "user_ids": set("u")}, ""},
		{"project rule", map[string]any{"project_id": "p", "role_ids": set("r")}, ""},
		{"no scope", map[string]any{"user_ids": set("u")}, "organization_id"},
		{"both scopes", map[string]any{"organization_id": "o", "project_id": "p", "user_ids": set("u")}, "project_id"},
		{"unknown scope", map[string]any{"project_id": unknownString, "user_ids": set("u")}, ""},
		{"invalid environment name", map[string]any{"organization_id": "o", "environment_name": "Prod",
			"user_ids": set("u")}, "environment_name"},
		{"unknown environment name", map[string]any{"organization_id": "o", "environment_name": unknownString,
			"user_ids": set("u")}, ""},
		{"nobody allowed", map[string]any{"organization_id": "o"}, "user_ids"},
		{"empty sets", map[string]any{"organization_id": "o", "user_ids": set(), "team_ids": set()}, "user_ids"},
		{"only a team", map[string]any{"organization_id": "o", "team_ids": set("t")}, ""},
		{"only a service account", map[string]any{"organization_id": "o", "service_account_ids": set("s")}, ""},
		{"only a release lifecycle", map[string]any{"organization_id": "o", "release_lifecycle_ids": set("l")}, ""},
		{"unknown set", map[string]any{"organization_id": "o", "role_ids": unknownSet}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["environment_name"] = tftypes.NewValue(tftypes.String, "production")
			for k, v := range tc.fields {
				if tv, ok := v.(tftypes.Value); ok {
					vals[k] = tv
				} else {
					vals[k] = tftypes.NewValue(tftypes.String, v)
				}
			}
			req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
			resp := &fwresource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, req, resp)
			if tc.wantAttr == "" {
				if resp.Diagnostics.HasError() {
					t.Fatalf("unexpected error: %v", resp.Diagnostics)
				}
				return
			}
			if resp.Diagnostics.ErrorsCount() != 1 {
				t.Fatalf("want one error on %s, got %v", tc.wantAttr, resp.Diagnostics)
			}
			d, ok := resp.Diagnostics.Errors()[0].(diag.DiagnosticWithPath)
			if !ok || !d.Path().Equal(path.Root(tc.wantAttr)) {
				t.Fatalf("want error on %s, got %v", tc.wantAttr, resp.Diagnostics)
			}
		})
	}
}
