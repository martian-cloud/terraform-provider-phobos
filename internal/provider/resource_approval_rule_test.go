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
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
)

func TestApprovalRule(t *testing.T) {
	var id string
	orgName := "tpb-approval-rule-org"
	ruleName := "tpb-approval-rule"
	saName := "tpb-approver"
	saPRN := prnutil.TypeServiceAccount.Build(orgName, saName)
	resourceName := "phobos_approval_rule.r"
	orgPRN := `"prn:organization:` + orgName + `"`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create an organization approval rule with one user.
			{
				Config: testApprovalRuleConfiguration(orgName, ruleName, "phobos_organization.org.id", `
	description        = "the first description"
	approvals_required = 1
	user_ids           = ["prn:user:martian"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckResourceAttr(resourceName, "name", ruleName),
					resource.TestCheckResourceAttr(resourceName, "description", "the first description"),
					resource.TestCheckResourceAttr(resourceName, "approvals_required", "1"),
					resource.TestCheckResourceAttrPair(resourceName, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckNoResourceAttr(resourceName, "project_id"),
					resource.TestCheckTypeSetElemAttr(resourceName, "user_ids.*", "prn:user:martian"),
					resource.TestCheckResourceAttr(resourceName, "team_ids.#", "0"),
					resource.TestCheckResourceAttr(resourceName, "service_account_ids.#", "0"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},

			// Import the state by ID, then by PRN. The import reads user_ids back as Global
			// IDs, while the configuration uses a PRN.
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_ids"},
			},
			{
				ResourceName:            resourceName,
				ImportStateId:           prnutil.TypeApprovalRule.Build(orgName, ruleName),
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_ids"},
			},

			// Change the description, replace the user with a service account (removing
			// user_ids clears it), and switch organization_id to the PRN: updated in place.
			{
				PreConfig: func() { testAccCreateServiceAccount(t, orgName, saName) },
				Config: testApprovalRuleConfiguration(orgName, ruleName, orgPRN, `
	description         = "the second description"
	approvals_required  = 1
	service_account_ids = ["`+saPRN+`"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "description", "the second description"),
					resource.TestCheckResourceAttr(resourceName, "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr(resourceName, "user_ids.#", "0"),
					resource.TestCheckTypeSetElemAttr(resourceName, "service_account_ids.*", saPRN),
				),
			},

			// Remove the description and add the user back: updated in place.
			{
				Config: testApprovalRuleConfiguration(orgName, ruleName, orgPRN, `
	approvals_required  = 1
	user_ids            = ["prn:user:martian"]
	service_account_ids = ["`+saPRN+`"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "description", ""),
					resource.TestCheckResourceAttr(resourceName, "user_ids.#", "1"),
					resource.TestCheckResourceAttr(resourceName, "service_account_ids.#", "1"),
				),
			},

			// More approvals than approvers is refused at plan, before the replacement.
			{
				Config: testApprovalRuleConfiguration(orgName, ruleName, orgPRN, `
	approvals_required  = 3
	user_ids            = ["prn:user:martian"]
	service_account_ids = ["`+saPRN+`"]`),
				ExpectError: regexp.MustCompile(`Invalid approvals_required`),
			},

			// approvals_required cannot be updated: the rule is replaced.
			{
				Config: testApprovalRuleConfiguration(orgName, ruleName, orgPRN, `
	approvals_required  = 2
	user_ids            = ["prn:user:martian"]
	service_account_ids = ["`+saPRN+`"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(resourceName, "id", &id),
					resource.TestCheckResourceAttr(resourceName, "approvals_required", "2"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

func TestApprovalRuleInProject(t *testing.T) {
	var id string
	orgName := "tpb-approval-rule-project-org"
	ruleName := "tpb-project-approval-rule"
	resourceName := "phobos_approval_rule.r"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testApprovalRuleInProjectConfiguration(orgName, ruleName, "phobos_project.p.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.p", "id"),
					resource.TestCheckNoResourceAttr(resourceName, "organization_id"),
					testCaptureAttr(resourceName, "id", &id),
				),
			},
			{
				ResourceName:            resourceName,
				ImportStateId:           prnutil.TypeApprovalRule.Build(orgName, "p", ruleName),
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_ids"},
			},
			// Another project: replaced.
			{
				Config: testApprovalRuleInProjectConfiguration(orgName, ruleName, "phobos_project.other.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(resourceName, "id", &id),
					resource.TestCheckResourceAttrPair(resourceName, "project_id", "phobos_project.other", "id"),
				),
			},
		},
	})
}

func testApprovalRuleConfiguration(orgName, ruleName, organizationID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_approval_rule" "r" {
	organization_id    = %s
	name               = "%s"
	%s
}
`, createOrganization(orgName, "a test organization"), organizationID, ruleName, extra)
}

func testApprovalRuleInProjectConfiguration(orgName, ruleName, projectID string) string {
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

resource "phobos_approval_rule" "r" {
	project_id         = %s
	name               = "%s"
	approvals_required = 1
	user_ids           = ["prn:user:martian"]
}
`, createOrganization(orgName, "a test organization"), projectID, ruleName)
}

// testAccCreateServiceAccount creates an organization service account through the API, for
// tests that need one as a principal. Deleting the organization deletes it.
func testAccCreateServiceAccount(t *testing.T, orgName, name string) {
	t.Helper()
	ctx := context.Background()
	c, err := newPhobosClient(ctx, &providerData{})
	if err != nil {
		t.Fatalf("creating the Phobos client: %v", err)
	}
	_, err = c.ServiceAccountsClient.CreateServiceAccount(ctx, &pb.CreateServiceAccountRequest{
		Name:  name,
		OrgId: new(prnutil.TypeOrganization.Build(orgName)),
		Scope: pb.ScopeType_ORGANIZATION,
		OidcTrustPolicies: []*pb.OIDCTrustPolicy{{
			Issuer:      "https://issuer.example.com",
			BoundClaims: map[string]string{"sub": "tpb"},
		}},
	})
	if err != nil {
		t.Fatalf("creating service account %s in %s: %v", name, orgName, err)
	}
}

// TestApprovalRuleValidateConfig checks the scope, name, description and approval count rules
// at plan time. Values unknown until apply are not checked.
func TestApprovalRuleValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &approvalRuleResource{}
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
	unknownNumber := tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)

	for _, tc := range []struct {
		name     string
		fields   map[string]any
		wantAttr string // "" for no error
	}{
		{"organization rule", map[string]any{"organization_id": "o"}, ""},
		{"project rule", map[string]any{"project_id": "p"}, ""},
		{"no scope", map[string]any{}, "organization_id"},
		{"both scopes", map[string]any{"organization_id": "o", "project_id": "p"}, "project_id"},
		{"unknown scope", map[string]any{"organization_id": unknownString}, ""},
		{"invalid name", map[string]any{"organization_id": "o", "name": "Not-Valid"}, "name"},
		{"name ending in a dash", map[string]any{"organization_id": "o", "name": "rule-"}, "name"},
		{"unknown name", map[string]any{"organization_id": "o", "name": unknownString}, ""},
		{"long description", map[string]any{"organization_id": "o", "description": string(make([]byte, 101))}, "description"},
		{"zero approvals", map[string]any{"organization_id": "o", "approvals_required": 0}, "approvals_required"},
		{"approvals above approvers", map[string]any{"organization_id": "o", "approvals_required": 3,
			"user_ids": set("u1"), "service_account_ids": set("s1")}, "approvals_required"},
		{"approvals equal to approvers", map[string]any{"organization_id": "o", "approvals_required": 2,
			"user_ids": set("u1"), "service_account_ids": set("s1")}, ""},
		{"no approvers", map[string]any{"organization_id": "o", "user_ids": tftypes.NewValue(setType, nil)}, "approvals_required"},
		{"teams lift the limit", map[string]any{"organization_id": "o", "approvals_required": 5,
			"team_ids": set("t1")}, ""},
		{"unknown approvers", map[string]any{"organization_id": "o", "approvals_required": 5,
			"user_ids": unknownSet}, ""},
		{"unknown approvals", map[string]any{"organization_id": "o", "approvals_required": unknownNumber}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["name"] = tftypes.NewValue(tftypes.String, "rule")
			vals["approvals_required"] = tftypes.NewValue(tftypes.Number, 1)
			vals["user_ids"] = set("u1")
			for k, v := range tc.fields {
				switch tv := v.(type) {
				case tftypes.Value:
					vals[k] = tv
				case int:
					vals[k] = tftypes.NewValue(tftypes.Number, tv)
				default:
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
