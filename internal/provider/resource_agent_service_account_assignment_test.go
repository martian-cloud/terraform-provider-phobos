package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// TestAgentServiceAccountAssignment tests creation, reading, import and deletion of an agent
// service account assignment.
//
// The service account is passed as a PRN and the agent as a Global ID, on purpose: Read
// resolves both inputs to Global IDs and matches on those, so a PRN input must still be found
// on refresh.
func TestAgentServiceAccountAssignment(t *testing.T) {
	const addr = "phobos_agent_service_account_assignment.asa"
	orgName := "test-agent-sa-assignment-org"
	var id string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back the assignment.
			{
				Config: testAgentServiceAccountAssignmentConfiguration(orgName, "phobos_agent.a.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttrPair(addr, "agent_id", "phobos_agent.a", "id"),
					resource.TestCheckResourceAttr(addr, "service_account_id", "prn:service_account:"+orgName+"/test-agent-sa-assignment-sa"),
					testCaptureAttr(addr, "id", &id),
				),
			},

			// Re-apply the same configuration and read back. With a PRN service account input,
			// this is the step that fails if Read matched the raw input against Global IDs: the
			// resource would drop from state and plan a recreate.
			{
				Config: testAgentServiceAccountAssignmentConfiguration(orgName, "phobos_agent.a.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
				),
			},

			// Import by "<agent_id>/<service_account_id>". The configuration names the service
			// account by PRN, so the import ID takes its Global ID from the service account
			// resource; the next plan's PRN is then a form switch, not a replacement.
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateIdFunc: testAgentServiceAccountAssignmentImportID,
				ImportStateCheck:  testAgentServiceAccountAssignmentImportStateCheck,
			},

			// Switch agent_id to the agent's PRN: an in-place update that keeps the assignment.
			{
				Config: testAgentServiceAccountAssignmentConfiguration(orgName, `"prn:agent:`+orgName+`/test-agent-sa-assignment-agent"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "agent_id", "prn:agent:"+orgName+"/test-agent-sa-assignment-agent"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestAgentServiceAccountAssignmentWrongScopeFailsAtPlan checks that a project service account
// named by PRN fails the plan, before anything is created.
func TestAgentServiceAccountAssignmentWrongScopeFailsAtPlan(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: `
resource "phobos_agent_service_account_assignment" "bad" {
	agent_id           = "prn:agent:test-agent-sa-assignment-plan-org/agent"
	service_account_id = "prn:service_account:test-agent-sa-assignment-plan-org/project/sa"
}
`,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Service account cannot be assigned to the agent`),
		}},
	})
}

func TestAgentServiceAccountScopeProblem(t *testing.T) {
	for _, tc := range []struct {
		name, agent, serviceAccount, want string
	}{
		{"same organization", "prn:agent:o/a", "prn:service_account:o/sa", ""},
		{"other organization", "prn:agent:o/a", "prn:service_account:x/sa", `belongs to organization "x"`},
		{"project service account", "prn:agent:o/a", "prn:service_account:o/p/sa", "project service account"},
		{"global service account", "prn:agent:o/a", "prn:service_account:sa", "global service account"},
		{"shared agent, global service account", "prn:agent:a", "prn:service_account:sa", ""},
		{"shared agent, organization service account", "prn:agent:a", "prn:service_account:o/sa", "shared agent"},
		{"agent GID", "QUdFTlQ", "prn:service_account:o/p/sa", ""},
		{"service account GID", "prn:agent:o/a", "U0VSVklDRQ", ""},
		{"wrong PRN type", "prn:project:o/a", "prn:service_account:x/sa", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agentServiceAccountScopeProblem(tc.agent, tc.serviceAccount)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("agentServiceAccountScopeProblem(%q, %q) = %q, want one containing %q",
					tc.agent, tc.serviceAccount, got, tc.want)
			}
		})
	}
}

func TestParseImportIDPair(t *testing.T) {
	agentGID, saGID := "QUdFTlRfMWY4ZTVhOTI", "U0VSVklDRV9BQ0NPVU5U"
	if a, s, err := parseImportIDPair(agentGID+"/"+saGID, "agent", "service account"); err != nil || a != agentGID || s != saGID {
		t.Fatalf("got %q, %q, %v; want %q, %q, nil", a, s, err, agentGID, saGID)
	}
	for _, tc := range []struct{ id, want string }{
		{"/" + saGID, "may be empty"},
		{agentGID + "/", "may be empty"},
		{agentGID, "expected 2"},
		{agentGID + "/" + saGID + "/x", "expected 2"},
		{"prn:agent:o/a/" + saGID, "PRNs cannot be used"},
	} {
		_, _, err := parseImportIDPair(tc.id, "agent", "service account")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseImportIDPair(%q) error = %v; want one containing %q", tc.id, err, tc.want)
		}
	}
	if _, _, err := parseImportIDPair("prn:agent:o/a/x", "agent", "service account"); err == nil ||
		!strings.Contains(err.Error(), "agent GID") || !strings.Contains(err.Error(), "service account GID") {
		t.Errorf("the PRN error must name the agent and the service account: %v", err)
	}
}

// testAgentServiceAccountAssignmentImportID builds the composite import ID from the Global IDs
// of the agent and service account in state.
func testAgentServiceAccountAssignmentImportID(s *terraform.State) (string, error) {
	agent, ok := s.RootModule().Resources["phobos_agent.a"]
	if !ok {
		return "", fmt.Errorf("phobos_agent.a not found in state")
	}
	sa, ok := s.RootModule().Resources["phobos_service_account.sa"]
	if !ok {
		return "", fmt.Errorf("phobos_service_account.sa not found in state")
	}
	return agent.Primary.ID + "/" + sa.Primary.ID, nil
}

// testAgentServiceAccountAssignmentImportStateCheck checks the imported assignment holds both
// IDs and a generated id.
func testAgentServiceAccountAssignmentImportStateCheck(states []*terraform.InstanceState) error {
	if len(states) != 1 {
		return fmt.Errorf("expected one imported instance, got %d", len(states))
	}
	for _, name := range []string{"id", "agent_id", "service_account_id"} {
		if states[0].Attributes[name] == "" {
			return fmt.Errorf("imported state is missing %s", name)
		}
	}
	return nil
}

func testAgentServiceAccountAssignmentConfiguration(orgName, agentID string) string {
	return createOrganization(orgName, "a test organization") + fmt.Sprintf(`

resource "phobos_agent" "a" {
	name            = "test-agent-sa-assignment-agent"
	organization_id = phobos_organization.org.id
	tags            = ["asa"]
}

resource "phobos_service_account" "sa" {
	name                = "test-agent-sa-assignment-sa"
	organization_id     = phobos_organization.org.id
	oidc_trust_policies = [{ bound_claims = { sub = "some-subject" }, issuer = "https://issuer.example.com/" }]
}

resource "phobos_agent_service_account_assignment" "asa" {
	# agent by Global ID or PRN, service account by PRN: both input forms exercised.
	agent_id           = %s
	service_account_id = "prn:service_account:${phobos_organization.org.name}/${phobos_service_account.sa.name}"
}
`, agentID)
}
