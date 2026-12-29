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

// testLifecycleTemplateHCL returns a minimal valid lifecycle template with one stage per environment.
func testLifecycleTemplateHCL(environments ...string) string {
	var s string
	for _, e := range environments {
		s += fmt.Sprintf(`stage "%[1]s" {
  deployment {
    environment = "%[1]s"
  }
}
`, e)
	}
	return s
}

func TestReleaseLifecycle(t *testing.T) {
	var id, templateID string
	orgName := "test-release-lifecycle-org"
	projectName := "test-release-lifecycle-project"
	name := "test-release-lifecycle"
	dev := testLifecycleTemplateHCL("dev")
	devProd := testLifecycleTemplateHCL("dev", "prod")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back an organization release lifecycle.
			{
				Config: testReleaseLifecycleConfiguration(orgName, projectName,
					"organization_id = phobos_organization.org.id", name, dev),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_release_lifecycle.rl", "name", name),
					resource.TestCheckResourceAttr("phobos_release_lifecycle.rl", "hcl_data", dev),
					resource.TestCheckResourceAttrPair("phobos_release_lifecycle.rl", "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr("phobos_release_lifecycle.rl", "project_id"),
					resource.TestCheckResourceAttrSet("phobos_release_lifecycle.rl", "id"),
					testCaptureAttr("phobos_release_lifecycle.rl", "id", &id),
					testCaptureAttr("phobos_release_lifecycle.rl", "lifecycle_template_id", &templateID),
				),
			},

			// Import the state by ID, then by PRN. Import downloads the content.
			{
				ResourceName:      "phobos_release_lifecycle.rl",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "phobos_release_lifecycle.rl",
				ImportStateId:     "prn:release_lifecycle:" + orgName + "/" + name,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Change the content and switch organization_id to the organization's PRN: the
			// lifecycle is updated in place and points at a new lifecycle template.
			{
				Config: testReleaseLifecycleConfiguration(orgName, projectName,
					`organization_id = "prn:organization:`+orgName+`"`, name, devProd),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_release_lifecycle.rl", "id", &id),
					testCheckAttrChanged("phobos_release_lifecycle.rl", "lifecycle_template_id", &templateID),
					resource.TestCheckResourceAttr("phobos_release_lifecycle.rl", "hcl_data", devProd),
					resource.TestCheckResourceAttr("phobos_release_lifecycle.rl", "organization_id", "prn:organization:"+orgName),
				),
			},

			// Move it to the project: the lifecycle is replaced.
			{
				Config: testReleaseLifecycleConfiguration(orgName, projectName,
					"project_id = phobos_project.p.id", name, devProd),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged("phobos_release_lifecycle.rl", "id", &id),
					resource.TestCheckResourceAttrPair("phobos_release_lifecycle.rl", "project_id", "phobos_project.p", "id"),
					resource.TestCheckNoResourceAttr("phobos_release_lifecycle.rl", "organization_id"),
				),
			},

			// Import the project release lifecycle by PRN.
			{
				ResourceName:      "phobos_release_lifecycle.rl",
				ImportStateId:     "prn:release_lifecycle:" + orgName + "/" + projectName + "/" + name,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestReleaseLifecycleInvalidHCL checks a lifecycle template that does not decode fails at
// plan, before a lifecycle template that could never be deleted is uploaded.
func TestReleaseLifecycleInvalidHCL(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: testReleaseLifecycleConfiguration("test-release-lifecycle-hcl-org", "test-release-lifecycle-hcl-project",
				"organization_id = phobos_organization.org.id", "bad", `stage "dev" {}`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Invalid lifecycle template`),
		}},
	})
}

func testReleaseLifecycleConfiguration(orgName, projectName, scope, name, hclData string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_release_lifecycle" "rl" {
	%s
	name     = "%s"
	hcl_data = %q
}
`, createOrganization(orgName, "a test organization"), projectName, scope, name, hclData)
}

// TestReleaseLifecycleValidateConfig checks the plan-time rules: exactly one of
// organization_id and project_id, the name, and decodable HCL. A value unknown until apply
// is not checked.
func TestReleaseLifecycleValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &releaseLifecycleResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	null := tftypes.NewValue(tftypes.String, nil)
	org, proj := str("prn:organization:o"), str("prn:project:o/p")
	valid := str(testLifecycleTemplateHCL("dev"))

	for _, tc := range []struct {
		name                       string
		org, proj, lname, hclValue tftypes.Value
		wantError                  bool
	}{
		{"organization", org, null, str("l1"), valid, false},
		{"project", null, proj, str("l1"), valid, false},
		{"both", org, proj, str("l1"), valid, true},
		{"neither", null, null, str("l1"), valid, true},
		{"organization unknown", unknown, null, str("l1"), valid, false},
		{"project unknown", null, unknown, str("l1"), valid, false},
		{"empty stage", org, null, str("l1"), str(`stage "dev" {}`), true},
		{"unclosed block", org, null, str("l1"), str(`stage "dev" {`), true},
		{"unknown attribute", org, null, str("l1"), str("foo = 1\n"), true},
		{"name and content unknown", org, null, unknown, unknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["organization_id"] = tc.org
			vals["project_id"] = tc.proj
			vals["name"] = tc.lname
			vals["hcl_data"] = tc.hclValue
			req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
			resp := &fwresource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, req, resp)
			if got := resp.Diagnostics.HasError(); got != tc.wantError {
				t.Fatalf("HasError = %v, want %v: %v", got, tc.wantError, resp.Diagnostics)
			}
		})
	}
}
