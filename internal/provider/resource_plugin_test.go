package provider

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestPlugin(t *testing.T) {
	var id string
	orgName := "tpc-plugin-org"
	name := "tpc-plugin"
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

func TestValidatePlugin(t *testing.T) {
	s := types.StringValue
	unknown := types.StringUnknown()
	for _, tc := range []struct {
		name   string
		config PluginModel
		want   []string // attribute paths with an error
	}{
		{"valid", PluginModel{Name: s("my-plugin"), RepositoryURL: s("https://example.com/repo")}, nil},
		{"empty repository URL", PluginModel{Name: s("my-plugin"), RepositoryURL: s("")}, nil},
		{"unknown values", PluginModel{Name: unknown, RepositoryURL: unknown}, nil},
		{"uppercase name", PluginModel{Name: s("MyPlugin"), RepositoryURL: s("")}, []string{"name"}},
		{"name of 65 characters", PluginModel{Name: s(strings.Repeat("p", 65)), RepositoryURL: s("")}, []string{"name"}},
		{"relative repository URL", PluginModel{Name: s("p"), RepositoryURL: s("example.com/repo")}, []string{"repository_url"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, e := range validatePlugin(tc.config) {
				got = append(got, e.path.String())
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("errors on %v, want %v", got, tc.want)
			}
		})
	}
}
