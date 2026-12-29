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

func TestMembership(t *testing.T) {
	var id string
	orgName := "test-membership-org"
	projectName := "test-membership-project"
	otherProjectName := "test-membership-other-project"
	resourceName := "phobos_membership.m"
	saName := "test-membership-sa"
	saPRN := prnutil.TypeServiceAccount.Build(orgName, saName)
	saResourceName := "phobos_membership.sa"
	var saMembershipID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create a project membership for the built-in user. The organization's creator
			// already has an organization membership, but a project membership is separate.
			{
				Config: testMembershipConfiguration(orgName, projectName, otherProjectName,
					`"prn:role:viewer"`, "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckResourceAttr(resourceName, "user_id", "prn:user:martian"),
					resource.TestCheckResourceAttr(resourceName, "role_id", "prn:role:viewer"),
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.p", "id"),
					resource.TestCheckNoResourceAttr(resourceName, "organization_id"),
					resource.TestCheckNoResourceAttr(resourceName, "team_id"),
					resource.TestCheckNoResourceAttr(resourceName, "service_account_id"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},

			// Import the state by ID, then by PRN. The import reads user_id and role_id back as Global IDs,
			// while the configuration uses their PRNs.
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_id", "role_id"},
			},
			{
				ResourceName: resourceName,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return "prn:membership:" + orgName + "/" + projectName + "/" + id, nil
				},
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_id", "role_id"},
			},

			// Change the role, and switch project_id to the project's PRN: updated in place.
			{
				Config: testMembershipConfiguration(orgName, projectName, otherProjectName,
					`"prn:role:developer"`, `"prn:project:`+orgName+`/`+projectName+`"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "role_id", "prn:role:developer"),
					resource.TestCheckResourceAttr(resourceName, "project_id", "prn:project:"+orgName+"/"+projectName),
				),
			},

			// Move the membership to another project: replaced.
			{
				Config: testMembershipConfiguration(orgName, projectName, otherProjectName,
					`"prn:role:developer"`, "phobos_project.other.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(resourceName, "id", &id),
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.other", "id"),
				),
			},

			// An organization membership for a service account, by its PRN: what an agent's
			// service account needs to claim the organization's jobs.
			{
				Config: testMembershipConfiguration(orgName, projectName, otherProjectName,
					`"prn:role:developer"`, "phobos_project.other.id") +
					testMembershipServiceAccountConfiguration(testPrincipalPRN),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(saResourceName, "id"),
					resource.TestCheckResourceAttr(saResourceName, "service_account_id", saPRN),
					resource.TestCheckResourceAttr(saResourceName, "role_id", "prn:role:developer"),
					resource.TestCheckResourceAttrPair(saResourceName, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(saResourceName, "project_id"),
					resource.TestCheckNoResourceAttr(saResourceName, "user_id"),
					resource.TestCheckNoResourceAttr(saResourceName, "team_id"),
					testCaptureAttr(saResourceName, "id", &saMembershipID),
				),
			},

			// Switch service_account_id to the service account's ID: updated in place.
			{
				Config: testMembershipConfiguration(orgName, projectName, otherProjectName,
					`"prn:role:developer"`, "phobos_project.other.id") +
					testMembershipServiceAccountConfiguration("phobos_service_account.principal.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(saResourceName, "id", &saMembershipID),
					resource.TestCheckResourceAttrPair(saResourceName, "service_account_id",
						"phobos_service_account.principal", "id"),
				),
			},

			// The organization's creator is already its owner, so a second organization
			// membership for that user is refused.
			{
				Config: fmt.Sprintf(`
%s

resource "phobos_membership" "org" {
	user_id         = "prn:user:martian"
	role_id         = "prn:role:viewer"
	organization_id = phobos_organization.org.id
}
`, createOrganization(orgName, "a test organization")),
				ExpectError: regexp.MustCompile(`code = AlreadyExists`),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestGlobalMembership creates a membership with neither organization_id nor project_id,
// which needs admin mode, imports it and changes its role in place.
func TestGlobalMembership(t *testing.T) {
	var id string
	resourceName := "phobos_membership.global"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "phobos_membership" "global" {
	user_id = "prn:user:martian"
	role_id = "prn:role:viewer"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckNoResourceAttr(resourceName, "organization_id"),
					resource.TestCheckNoResourceAttr(resourceName, "project_id"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_id", "role_id"},
			},
			// Changing the role of a global membership is in place too.
			{
				Config: `
resource "phobos_membership" "global" {
	user_id = "prn:user:martian"
	role_id = "prn:role:developer"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "role_id", "prn:role:developer"),
				),
			},
		},
	})
}

// testMembershipServiceAccountConfiguration returns an organization service account and an
// organization membership for it, naming it by serviceAccountID.
func testMembershipServiceAccountConfiguration(serviceAccountID string) string {
	return testPrincipalServiceAccount("test-membership-sa") + fmt.Sprintf(`
resource "phobos_membership" "sa" {
	service_account_id = %s
	role_id            = "prn:role:developer"
	organization_id    = phobos_organization.org.id
}
`, serviceAccountID)
}

func testMembershipConfiguration(orgName, projectName, otherProjectName, roleID, projectID string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_project" "other" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_membership" "m" {
	user_id    = "prn:user:martian"
	role_id    = %s
	project_id = %s
}
`, createOrganization(orgName, "a test organization"), projectName, otherProjectName, roleID, projectID)
}

// TestMembershipValidateConfig checks the principal and scope rules at plan time, and the
// service account's scope when it and the scope are PRNs. Values unknown until apply, and
// Global IDs, are not checked.
func TestMembershipValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &membershipResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)

	for _, tc := range []struct {
		name     string
		fields   map[string]any
		wantAttr string // "" for no error
	}{
		{"user in project", map[string]any{"user_id": "u", "project_id": "p"}, ""},
		{"team in organization", map[string]any{"team_id": "t", "organization_id": "o"}, ""},
		{"global service account", map[string]any{"service_account_id": "s"}, ""},
		{"no principal", map[string]any{"organization_id": "o"}, "user_id"},
		{"two principals", map[string]any{"user_id": "u", "team_id": "t", "organization_id": "o"}, "user_id"},
		{"three principals", map[string]any{"user_id": "u", "team_id": "t", "service_account_id": "s"}, "user_id"},
		{"organization and project", map[string]any{"user_id": "u", "organization_id": "o", "project_id": "p"}, "project_id"},
		{"unknown principal", map[string]any{"user_id": unknown, "team_id": "t"}, ""},
		{"unknown scope", map[string]any{"user_id": "u", "organization_id": unknown, "project_id": "p"}, ""},
		{"organization service account in its organization", map[string]any{
			"service_account_id": "prn:service_account:o/sa", "organization_id": "prn:organization:o"}, ""},
		{"organization service account in a project of its organization", map[string]any{
			"service_account_id": "prn:service_account:o/sa", "project_id": "prn:project:o/p"}, ""},
		{"project service account in its project", map[string]any{
			"service_account_id": "prn:service_account:o/p/sa", "project_id": "prn:project:o/p"}, ""},
		{"global service account in an organization", map[string]any{
			"service_account_id": "prn:service_account:sa", "organization_id": "prn:organization:o"}, "service_account_id"},
		{"service account of another organization", map[string]any{
			"service_account_id": "prn:service_account:x/sa", "organization_id": "prn:organization:o"}, "service_account_id"},
		{"project service account in an organization", map[string]any{
			"service_account_id": "prn:service_account:o/p/sa", "organization_id": "prn:organization:o"}, "service_account_id"},
		{"service account of another project", map[string]any{
			"service_account_id": "prn:service_account:o/q/sa", "project_id": "prn:project:o/p"}, "service_account_id"},
		{"organization service account in a global membership", map[string]any{
			"service_account_id": "prn:service_account:o/sa"}, "service_account_id"},
		{"scope as a Global ID", map[string]any{
			"service_account_id": "prn:service_account:x/sa", "organization_id": "T1JHQU5J"}, ""},
		{"service account as a Global ID", map[string]any{
			"service_account_id": "U0VSVklDRQ", "organization_id": "prn:organization:o"}, ""},
		{"unknown service account", map[string]any{
			"service_account_id": unknown, "organization_id": "prn:organization:o"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["role_id"] = tftypes.NewValue(tftypes.String, "prn:role:viewer")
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
