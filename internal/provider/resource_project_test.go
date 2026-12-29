package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestProject(t *testing.T) {
	var id string
	orgName := "test-project-org"
	createName := "test-project"
	createDescription := "this is test-project, a test project"
	updatedDescription := "this is an updated description for test-project, a test project"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back a project with the defaults.
			{
				Config: testProjectConfiguration(orgName, createName, createDescription, "phobos_organization.org.id", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_project.p", "name", createName),
					resource.TestCheckResourceAttr("phobos_project.p", "description", createDescription),
					resource.TestCheckResourceAttr("phobos_project.p", "pipeline_token_sub_claim_expression", "${project_prn}"),
					resource.TestCheckResourceAttrPair("phobos_project.p", "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckResourceAttrSet("phobos_project.p", "id"),
					testCaptureAttr("phobos_project.p", "id", &id),
				),
			},

			// Import the state by ID, then by PRN.
			{
				ResourceName:      "phobos_project.p",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "phobos_project.p",
				ImportStateId:     "prn:project:" + orgName + "/" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update the description and the sub claim expression, and switch organization_id to
			// the organization's PRN: the project is updated in place.
			{
				Config: testProjectConfiguration(orgName, createName, updatedDescription,
					`"prn:organization:`+orgName+`"`, `pipeline_token_sub_claim_expression = "$${project_prn}/release"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_project.p", "id", &id),
					resource.TestCheckResourceAttr("phobos_project.p", "description", updatedDescription),
					resource.TestCheckResourceAttr("phobos_project.p", "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr("phobos_project.p", "pipeline_token_sub_claim_expression", "${project_prn}/release"),
				),
			},

			// Remove the optional attributes: they go back to their defaults.
			{
				Config: fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}
`, createOrganization(orgName, "a test organization"), createName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_project.p", "description", ""),
					resource.TestCheckResourceAttr("phobos_project.p", "pipeline_token_sub_claim_expression", "${project_prn}"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestProjectInvalidRenameKeepsProject checks that a rename to a name Phobos refuses fails at
// plan. A rename replaces the project, so a failure at apply would delete the project first.
func TestProjectInvalidRenameKeepsProject(t *testing.T) {
	const addr = "phobos_project.p"
	orgName := "test-project-rename-org"
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testProjectConfiguration(orgName, "test-project-rename", "", "phobos_organization.org.id", ""),
				Check:  testCaptureAttr(addr, "id", &id),
			},
			{
				Config:      testProjectConfiguration(orgName, "Bad_Name", "", "phobos_organization.org.id", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`must contain only lowercase letters`),
			},
			{
				Config: testProjectConfiguration(orgName, "test-project-rename", "", "phobos_organization.org.id", ""),
				Check:  testCheckAttrUnchanged(addr, "id", &id),
			},
		},
	})
}

func testProjectConfiguration(orgName, name, description, organizationID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	description     = "%s"
	organization_id = %s
	%s
}
`, createOrganization(orgName, "a test organization"), name, description, organizationID, extra)
}

// TestProjectValidateConfig checks the pipeline token sub claim expression rules at plan time.
// A value unknown until apply is not checked.
func TestProjectValidateConfig(t *testing.T) {
	s := types.StringValue
	model := func(expression types.String) ProjectModel {
		return ProjectModel{ID: types.StringNull(), Name: s("p"), Description: s(""), OrganizationID: s("o"),
			PipelineTokenSubClaimExpression: expression}
	}
	for _, tc := range []struct {
		name       string
		expression types.String
		want       string // attribute paths with an error
	}{
		{"default", s("${project_prn}"), ""},
		{"with a suffix", s("${project_prn}/${pipeline_type}"), ""},
		{"256 characters", s("${project_prn}/" + strings.Repeat("x", 256-len("${project_prn}/"))), ""},
		{"257 characters", s("${project_prn}/" + strings.Repeat("x", 257-len("${project_prn}/"))), "pipeline_token_sub_claim_expression"},
		{"no project PRN", s("${pipeline_type}"), "pipeline_token_sub_claim_expression"},
		{"project PRN not first", s("x/${project_prn}"), "pipeline_token_sub_claim_expression"},
		{"suffix without a slash", s("${project_prn}-x"), "pipeline_token_sub_claim_expression"},
		{"empty", s(""), "pipeline_token_sub_claim_expression"},
		{"null", types.StringNull(), ""},
		{"unknown", types.StringUnknown(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testErrorPaths(testValidateConfig(t, &projectResource{}, model(tc.expression))); got != tc.want {
				t.Fatalf("errors on %q, want %q", got, tc.want)
			}
		})
	}
}
