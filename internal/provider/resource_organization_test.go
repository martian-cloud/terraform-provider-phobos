package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestOrganization(t *testing.T) {
	createName := "tpo-org"
	createDescription := "this is tpo-org, a test organization"
	updatedDescription := "this is an updated description for tpo-org, a test organization"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back an organization.
			{
				Config: createOrganization(createName, createDescription),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_organization.org", "name", createName),
					resource.TestCheckResourceAttr("phobos_organization.org", "description", createDescription),
					resource.TestCheckResourceAttrSet("phobos_organization.org", "id"),
				),
			},

			// Import the state by ID.
			{
				ResourceName:      "phobos_organization.org",
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Import the state by PRN.
			{
				ResourceName:      "phobos_organization.org",
				ImportStateId:     "prn:organization:" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update and read.
			{
				Config: createOrganization(createName, updatedDescription),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_organization.org", "name", createName),
					resource.TestCheckResourceAttr("phobos_organization.org", "description", updatedDescription),
				),
			},

			// Remove the description: it is cleared.
			{
				Config: fmt.Sprintf(`
resource "phobos_organization" "org" {
	name = "%s"
}
`, createName),
				Check: resource.TestCheckResourceAttr("phobos_organization.org", "description", ""),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// createOrganization returns the configuration of the organization each test creates as the
// parent of its resources, as the Tharsis provider's tests create a root group.
func createOrganization(name, description string) string {
	return fmt.Sprintf(`
resource "phobos_organization" "org" {
	name        = "%s"
	description = "%s"
}
`, name, description)
}
