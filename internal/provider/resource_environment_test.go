package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestEnvironment(t *testing.T) {
	var id string
	orgName := "test-environment-org"
	projectName := "test-environment-project"
	createName := "test-environment"
	createDescription := "this is test-environment, a test environment"
	updatedDescription := "this is an updated description for test-environment, a test environment"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back an environment.
			{
				Config: testEnvironmentConfiguration(orgName, projectName, createName,
					`description = "`+createDescription+`"`, "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_environment.e", "name", createName),
					resource.TestCheckResourceAttr("phobos_environment.e", "description", createDescription),
					resource.TestCheckResourceAttrPair("phobos_environment.e", "project_id", "phobos_project.p", "id"),
					resource.TestCheckResourceAttrSet("phobos_environment.e", "id"),
					testCaptureAttr("phobos_environment.e", "id", &id),
				),
			},

			// Import the state by ID, then by PRN.
			{
				ResourceName:      "phobos_environment.e",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "phobos_environment.e",
				ImportStateId:     "prn:environment:" + orgName + "/" + projectName + "/" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update the description and switch project_id to the project's PRN: the environment
			// is updated in place.
			{
				Config: testEnvironmentConfiguration(orgName, projectName, createName,
					`description = "`+updatedDescription+`"`, `"prn:project:`+orgName+`/`+projectName+`"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_environment.e", "id", &id),
					resource.TestCheckResourceAttr("phobos_environment.e", "description", updatedDescription),
					resource.TestCheckResourceAttr("phobos_environment.e", "project_id", "prn:project:"+orgName+"/"+projectName),
				),
			},

			// Remove the description: it is cleared in place.
			{
				Config: testEnvironmentConfiguration(orgName, projectName, createName, "", "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_environment.e", "id", &id),
					resource.TestCheckResourceAttr("phobos_environment.e", "description", ""),
				),
			},

			// Rename the environment: it is replaced.
			{
				Config: testEnvironmentConfiguration(orgName, projectName, createName+"-renamed", "", "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged("phobos_environment.e", "id", &id),
					resource.TestCheckResourceAttr("phobos_environment.e", "name", createName+"-renamed"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

func testEnvironmentConfiguration(orgName, projectName, name, extra, projectID string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_environment" "e" {
	name       = "%s"
	project_id = %s
	%s
}
`, createOrganization(orgName, "a test organization"), projectName, name, projectID, extra)
}
