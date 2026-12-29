package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestPlugin(t *testing.T) {
	var id string
	orgName := "test-plugin-org"
	name := "test-plugin"
	addr := "phobos_plugin.pl"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create with the defaults.
			{
				Config: testPluginConfiguration(orgName, name, "phobos_organization.org.id", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", name),
					resource.TestCheckResourceAttr(addr, "repository_url", ""),
					resource.TestCheckResourceAttr(addr, "private", "false"),
					resource.TestCheckResourceAttrPair(addr, "organization_id", "phobos_organization.org", "id"),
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
				ImportStateId:     "prn:plugin:" + orgName + "/" + name,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Set the repository URL and make it private, and switch organization_id to the
			// organization's PRN: all in place.
			{
				Config: testPluginConfiguration(orgName, name, `"prn:organization:`+orgName+`"`, `
	repository_url = "https://example.invalid/phobos-plugin-tpc"
	private        = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "repository_url", "https://example.invalid/phobos-plugin-tpc"),
					resource.TestCheckResourceAttr(addr, "private", "true"),
					resource.TestCheckResourceAttr(addr, "organization_id", "prn:organization:"+orgName),
				),
			},

			// Remove the optional attributes: they go back to their defaults, in place.
			{
				Config: testPluginConfiguration(orgName, name, "phobos_organization.org.id", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "repository_url", ""),
					resource.TestCheckResourceAttr(addr, "private", "false"),
				),
			},

			// Rename it: a replacement.
			{
				Config: testPluginConfiguration(orgName, name+"-renamed", "phobos_organization.org.id", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "name", name+"-renamed"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

func testPluginConfiguration(orgName, name, organizationID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_plugin" "pl" {
	name            = "%s"
	organization_id = %s
	%s
}
`, createOrganization(orgName, "a test organization"), name, organizationID, extra)
}

// TestPluginValidateConfig checks the plan-time rules; the name is left to its attribute
// validator. A value unknown until apply is not checked.
func TestPluginValidateConfig(t *testing.T) {
	s := types.StringValue
	null, unknown := types.StringNull(), types.StringUnknown()
	model := func(repositoryURL types.String) PluginModel {
		return PluginModel{ID: null, Name: s("my-plugin"), OrganizationID: s("o"), RepositoryURL: repositoryURL,
			Private: types.BoolNull()}
	}
	for _, tc := range []struct {
		name   string
		config PluginModel
		want   string // attribute paths with an error
	}{
		{"valid", model(s("https://example.com/repo")), ""},
		{"empty repository URL", model(s("")), ""},
		{"unknown repository URL", model(unknown), ""},
		{"relative repository URL", model(s("example.com/repo")), "repository_url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testErrorPaths(testValidateConfig(t, &pluginResource{}, tc.config)); got != tc.want {
				t.Fatalf("errors on %q, want %q", got, tc.want)
			}
		})
	}
}
