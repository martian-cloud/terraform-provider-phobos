package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
)

// Reference attributes accept either a Global ID or a PRN. For each one these tests check
// that a PRN works on create; that switching between the two forms of the same object
// neither replaces the resource nor leaves a diff, and that state keeps the configured
// form; and that moving the reference to a different object still replaces the resource,
// or updates it in place where the API can change the reference. The Global ID step also
// stands in for an import, which stores the reference as a Global ID: the next step, back to
// the PRN, is the update a user sees after importing.
//
// The resource framework runs a follow-up plan after every step and fails on a non-empty
// one, so every step also proves the configuration has settled.
//
// Not covered: team_id and team_ids, because the provider cannot create a team and a test
// Phobos has none. user_id and user_ids have no move step: the built-in user is the only one.

// prnRefOrgName and prnRefOtherOrgName are the organizations these tests create.
const (
	prnRefOrgName      = "test-prn-reference-org"
	prnRefOtherOrgName = "test-prn-reference-other-org"
)

// prnRefCase describes one reference attribute under test.
type prnRefCase struct {
	name     string // test name suffix
	resource string // resource address, e.g. phobos_project.prn_target
	// attr is the reference attribute; a set of references is written as "<attr>.*".
	attr string
	// gid and prn are the attribute's value in configuration: an expression for the Global
	// ID form, and the PRN form as a string. other is a PRN of a different object, or "" when
	// there is none to move to. gid is "" when the object is not declared in the
	// configuration (a role or a user); the test then looks the Global ID up.
	gid, prn, other string
	// gidAddr names the resource whose id equals the reference in its Global ID form.
	gidAddr string
	// moveInPlace is set when the API updates the reference, so a move does not replace.
	moveInPlace bool
	// config returns the full configuration with the reference set to ref.
	config func(ref string) string
}

// isSet reports whether the case's attribute is a set of references.
func (c prnRefCase) isSet() bool { return strings.HasSuffix(c.attr, ".*") }

// checkRef checks that the attribute holds value.
func (c prnRefCase) checkRef(addr, value string) resource.TestCheckFunc {
	if c.isSet() {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, strings.TrimSuffix(c.attr, "*")+"#", "1"),
			resource.TestCheckTypeSetElemAttr(addr, c.attr, value),
		)
	}
	return resource.TestCheckResourceAttr(addr, c.attr, value)
}

// checkRefGID checks that the attribute holds the Global ID: gidAddr's id, or gidValue.
func (c prnRefCase) checkRefGID(addr, gidValue string) resource.TestCheckFunc {
	if c.gidAddr == "" {
		return c.checkRef(addr, gidValue)
	}
	if c.isSet() {
		return resource.TestCheckTypeSetElemAttrPair(addr, c.attr, c.gidAddr, "id")
	}
	return resource.TestCheckResourceAttrPair(addr, c.attr, c.gidAddr, "id")
}

// resolved returns the case with gid set: a case whose object is not declared in the
// configuration gets the Global ID of its PRN, looked up in Phobos. It also returns that
// Global ID, "" for the other cases and when acceptance tests are not enabled.
func (c prnRefCase) resolved(t *testing.T) (prnRefCase, string) {
	t.Helper()
	// Without TF_ACC, resource.Test skips the test before it needs the Global ID.
	if c.gid != "" || os.Getenv(resource.EnvTfAcc) == "" {
		return c, ""
	}
	ctx := context.Background()
	gid, err := resolveObjectGID(ctx, testPhobosClient(ctx, t), c.prn, prnutil.MustParseAny(c.prn).Type())
	if err != nil {
		t.Fatalf("looking up %s: %v", c.prn, err)
	}
	c.gid = quoted(gid)
	return c, gid
}

func prnRefCases() []prnRefCase {
	org := prnutil.TypeOrganization.Build(prnRefOrgName)
	otherOrg := prnutil.TypeOrganization.Build(prnRefOtherOrgName)
	project := prnutil.TypeProject.Build(prnRefOrgName, "prn-project")
	project2 := prnutil.TypeProject.Build(prnRefOrgName, "prn-project2")
	sa := prnutil.TypeServiceAccount.Build(prnRefOrgName, "prn-sa")
	sa2 := prnutil.TypeServiceAccount.Build(prnRefOrgName, "prn-sa2")
	agent := prnutil.TypeAgent.Build(prnRefOrgName, "prn-agent")
	agent2 := prnutil.TypeAgent.Build(prnRefOrgName, "prn-agent2")
	template := prnutil.TypePipelineTemplate.Build(prnRefOrgName, "prn-project", "prn-template", "1.0.0")
	template2 := prnutil.TypePipelineTemplate.Build(prnRefOrgName, "prn-project", "prn-template2", "1.0.0")
	lifecycle := prnutil.TypeReleaseLifecycle.Build(prnRefOrgName, "prn-lifecycle")
	lifecycle2 := prnutil.TypeReleaseLifecycle.Build(prnRefOrgName, "prn-lifecycle2")
	user := prnutil.TypeUser.Build("martian")
	viewer, developer := prnutil.TypeRole.Build("viewer"), prnutil.TypeRole.Build("developer")

	// movePRN is the PRN of each part that is a case's alternate object.
	movePRN := map[string]string{
		"other_org": otherOrg, "project2": project2, "sa2": sa2, "agent2": agent2,
		"template2": template2, "lifecycle2": lifecycle2,
	}
	// withParts builds a case's config from the objects it uses. A part marked with
	// onMove is the case's alternate object; it is declared only in the step whose
	// reference names it, so the earlier steps do not read it on every command.
	withParts := func(body string, parts ...string) func(string) string {
		return func(ref string) string {
			var use []string
			for _, p := range parts {
				if alt, ok := strings.CutPrefix(p, "move:"); ok {
					if !strings.Contains(ref, `"`+movePRN[alt]+`"`) {
						continue
					}
					p = alt
				}
				use = append(use, p)
			}
			return prnRefBase(use...) + fmt.Sprintf(body, ref)
		}
	}
	onMove := func(part string) string { return "move:" + part }
	orgRef := func(body string, parts ...string) func(string) string {
		return withParts(body, append(parts, onMove("other_org"))...)
	}
	projectRef := func(body string, parts ...string) func(string) string {
		return withParts(body, append(parts, "project", onMove("project2"))...)
	}
	const orgGID, projectGID = "phobos_organization.org.id", "phobos_project.prn_project.id"
	const orgAddr, projectAddr = "phobos_organization.org", "phobos_project.prn_project"
	const policies = `oidc_trust_policies = [{bound_claims = {"sub" = "prn"}, issuer = "https://prn-test-issuer/"}]`

	return []prnRefCase{
		{"Project", "phobos_project.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_project" "prn_target" {
	name            = "prn-target"
	organization_id = %s
}`)},
		{"Environment", "phobos_environment.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_environment" "prn_target" {
	name       = "prn-target"
	project_id = %s
}`)},
		{"ServiceAccountOrganization", "phobos_service_account.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_service_account" "prn_target" {
	name            = "prn-target"
	organization_id = %s
	` + policies + `
}`)},
		{"ServiceAccountProject", "phobos_service_account.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_service_account" "prn_target" {
	name       = "prn-target"
	project_id = %s
	` + policies + `
}`)},
		{"Agent", "phobos_agent.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_agent" "prn_target" {
	name            = "prn-target"
	organization_id = %s
	tags            = ["prn"]
}`)},
		{"AgentAssignmentAgent", "phobos_agent_service_account_assignment.prn_target", "agent_id", "phobos_agent.prn_agent.id",
			agent, agent2, "phobos_agent.prn_agent", false, withParts(`
resource "phobos_agent_service_account_assignment" "prn_target" {
	agent_id           = %s
	service_account_id = phobos_service_account.prn_sa.id
}`, "agent", onMove("agent2"), "sa")},
		{"AgentAssignmentServiceAccount", "phobos_agent_service_account_assignment.prn_target", "service_account_id",
			"phobos_service_account.prn_sa.id", sa, sa2, "phobos_service_account.prn_sa", false, withParts(`
resource "phobos_agent_service_account_assignment" "prn_target" {
	agent_id           = phobos_agent.prn_agent.id
	service_account_id = %s
}`, "agent", "sa", onMove("sa2"))},
		{"MembershipRole", "phobos_membership.prn_target", "role_id", "", viewer, developer, "", true, withParts(`
resource "phobos_membership" "prn_target" {
	user_id    = "`+user+`"
	role_id    = %s
	project_id = phobos_project.prn_project.id
}`, "project")},
		{"MembershipUser", "phobos_membership.prn_target", "user_id", "", user, "", "", false, withParts(`
resource "phobos_membership" "prn_target" {
	user_id    = %s
	role_id    = "`+viewer+`"
	project_id = phobos_project.prn_project.id
}`, "project")},
		{"MembershipServiceAccount", "phobos_membership.prn_target", "service_account_id", "phobos_service_account.prn_sa.id",
			sa, sa2, "phobos_service_account.prn_sa", false, withParts(`
resource "phobos_membership" "prn_target" {
	service_account_id = %s
	role_id            = "`+viewer+`"
	organization_id    = phobos_organization.org.id
}`, "sa", onMove("sa2"))},
		{"MembershipOrganization", "phobos_membership.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false,
			// The organization's creator is already its owner, so the member is a service
			// account of the organization the membership is in.
			func(ref string) string {
				saAddr, parts := "phobos_service_account.prn_sa", []string{"sa"}
				if strings.Contains(ref, `"`+otherOrg+`"`) {
					saAddr, parts = "phobos_service_account.prn_other_org_sa", []string{"other_org", "other_org_sa"}
				}
				return prnRefBase(parts...) + fmt.Sprintf(`
resource "phobos_membership" "prn_target" {
	service_account_id = %s.id
	role_id            = "%s"
	organization_id    = %s
}`, saAddr, viewer, ref)
			}},
		{"MembershipProject", "phobos_membership.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_membership" "prn_target" {
	user_id    = "` + user + `"
	role_id    = "` + viewer + `"
	project_id = %s
}`)},
		{"ProjectVariable", "phobos_project_variable.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_project_variable" "prn_target" {
	project_id    = %s
	key           = "prn-target"
	value         = "v"
	pipeline_type = "RUNBOOK"
}`)},
		{"VCSProviderOrganization", "phobos_vcs_provider.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_vcs_provider" "prn_target" {
	name                = "prn-target"
	organization_id     = %s
	type                = "GITLAB"
	auth_type           = "OAUTH"
	oauth_client_id     = "prn-oauth-client-id"
	oauth_client_secret = "prn-oauth-client-secret" # nosec G101 -- test value
}`)},
		{"VCSProviderProject", "phobos_vcs_provider.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_vcs_provider" "prn_target" {
	name                = "prn-target"
	project_id          = %s
	type                = "GITLAB"
	auth_type           = "OAUTH"
	oauth_client_id     = "prn-oauth-client-id"
	oauth_client_secret = "prn-oauth-client-secret" # nosec G101 -- test value
}`)},
		{"Plugin", "phobos_plugin.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_plugin" "prn_target" {
	name            = "prn-target"
	organization_id = %s
}`)},
		{"ApprovalRuleOrganization", "phobos_approval_rule.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_approval_rule" "prn_target" {
	name               = "prn-target"
	organization_id    = %s
	approvals_required = 1
	user_ids           = ["` + user + `"]
}`)},
		{"ApprovalRuleProject", "phobos_approval_rule.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_approval_rule" "prn_target" {
	name               = "prn-target"
	project_id         = %s
	approvals_required = 1
	user_ids           = ["` + user + `"]
}`)},
		{"ApprovalRuleUsers", "phobos_approval_rule.prn_target", "user_ids.*", "", user, "", "", true, withParts(`
resource "phobos_approval_rule" "prn_target" {
	name               = "prn-target"
	organization_id    = phobos_organization.org.id
	approvals_required = 1
	user_ids           = [%s]
}`)},
		{"ApprovalRuleServiceAccounts", "phobos_approval_rule.prn_target", "service_account_ids.*", "phobos_service_account.prn_sa.id",
			sa, sa2, "phobos_service_account.prn_sa", true, withParts(`
resource "phobos_approval_rule" "prn_target" {
	name                = "prn-target"
	organization_id     = phobos_organization.org.id
	approvals_required  = 1
	service_account_ids = [%s]
}`, "sa", onMove("sa2"))},
		{"EnvironmentRuleOrganization", "phobos_environment_rule.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_environment_rule" "prn_target" {
	environment_name = "production"
	organization_id  = %s
	user_ids         = ["` + user + `"]
}`)},
		{"EnvironmentRuleProject", "phobos_environment_rule.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_environment_rule" "prn_target" {
	environment_name = "production"
	project_id       = %s
	user_ids         = ["` + user + `"]
}`)},
		{"EnvironmentRuleUsers", "phobos_environment_rule.prn_target", "user_ids.*", "", user, "", "", true, withParts(`
resource "phobos_environment_rule" "prn_target" {
	environment_name = "production"
	organization_id  = phobos_organization.org.id
	user_ids         = [%s]
}`)},
		{"EnvironmentRuleServiceAccounts", "phobos_environment_rule.prn_target", "service_account_ids.*", "phobos_service_account.prn_sa.id",
			sa, sa2, "phobos_service_account.prn_sa", true, withParts(`
resource "phobos_environment_rule" "prn_target" {
	environment_name    = "production"
	organization_id     = phobos_organization.org.id
	service_account_ids = [%s]
}`, "sa", onMove("sa2"))},
		{"EnvironmentRuleRoles", "phobos_environment_rule.prn_target", "role_ids.*", "", viewer, developer, "", true, withParts(`
resource "phobos_environment_rule" "prn_target" {
	environment_name = "production"
	organization_id  = phobos_organization.org.id
	role_ids         = [%s]
}`)},
		{"EnvironmentRuleReleaseLifecycles", "phobos_environment_rule.prn_target", "release_lifecycle_ids.*",
			"phobos_release_lifecycle.prn_lifecycle.id", lifecycle, lifecycle2, "phobos_release_lifecycle.prn_lifecycle", true, withParts(`
resource "phobos_environment_rule" "prn_target" {
	environment_name      = "production"
	organization_id       = phobos_organization.org.id
	release_lifecycle_ids = [%s]
}`, "lifecycle", onMove("lifecycle2"))},
		{"PipelineTemplate", "phobos_pipeline_template.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_pipeline_template" "prn_target" {
	name             = "prn-target"
	semantic_version = "1.0.0"
	project_id       = %s
	hcl_data         = ` + quoted(testPipelineTemplateHCL("prn")) + `
}`)},
		{"ReleaseLifecycleOrganization", "phobos_release_lifecycle.prn_target", "organization_id", orgGID, org, otherOrg, orgAddr, false, orgRef(`
resource "phobos_release_lifecycle" "prn_target" {
	name            = "prn-target"
	organization_id = %s
	hcl_data        = ` + quoted(testLifecycleTemplateHCL("dev")) + `
}`)},
		{"ReleaseLifecycleProject", "phobos_release_lifecycle.prn_target", "project_id", projectGID, project, project2, projectAddr, false, projectRef(`
resource "phobos_release_lifecycle" "prn_target" {
	name       = "prn-target"
	project_id = %s
	hcl_data   = ` + quoted(testLifecycleTemplateHCL("dev")) + `
}`)},
		{"PipelineScheduleProject", "phobos_pipeline_schedule.prn_target", "project_id", projectGID, project, project2, projectAddr, false,
			// The template belongs to the project the schedule is in.
			func(ref string) string {
				templateAddr, parts := "phobos_pipeline_template.prn_template", []string{"project", "template"}
				if strings.Contains(ref, `"`+project2+`"`) {
					templateAddr, parts = "phobos_pipeline_template.prn_project2_template", []string{"project", "project2", "project2_template"}
				}
				return prnRefBase(parts...) + fmt.Sprintf(`
resource "phobos_pipeline_schedule" "prn_target" {
	name                 = "prn-target"
	project_id           = %s
	pipeline_template_id = %s.id
	pipeline_type        = "RUNBOOK"
	cron_expression      = "0 2 * * *"
}`, ref, templateAddr)
			}},
		{"PipelineScheduleTemplate", "phobos_pipeline_schedule.prn_target", "pipeline_template_id", "phobos_pipeline_template.prn_template.id",
			template, template2, "phobos_pipeline_template.prn_template", true, withParts(`
resource "phobos_pipeline_schedule" "prn_target" {
	name                 = "prn-target"
	project_id           = phobos_project.prn_project.id
	pipeline_template_id = %s
	pipeline_type        = "RUNBOOK"
	cron_expression      = "0 2 * * *"
}`, "project", "template", onMove("template2"))},
	}
}

// prnRefBase declares the organization plus the named objects a case uses: "other_org" (a
// second organization), "project"/"project2" (projects), "sa"/"sa2" (service accounts),
// "other_org_sa" (a service account of the second organization), "agent"/"agent2" (agents),
// "template"/"template2" (pipeline templates of the first project), "project2_template" (a
// pipeline template of the second project) and "lifecycle"/"lifecycle2" (release
// lifecycles). Every Terraform command reads every declared object, so a case declares only
// what it uses.
func prnRefBase(parts ...string) string {
	var b strings.Builder
	b.WriteString(createOrganization(prnRefOrgName, "organization for the PRN reference tests"))
	for _, part := range parts {
		switch part {
		case "other_org":
			fmt.Fprintf(&b, `
resource "phobos_organization" "prn_other_org" {
	name        = "%s"
	description = "second organization for the PRN reference tests"
}
`, prnRefOtherOrgName)
		case "project", "project2":
			fmt.Fprintf(&b, `
resource "phobos_project" "prn_%[1]s" {
	name            = "prn-%[1]s"
	organization_id = phobos_organization.org.id
}
`, part)
		case "sa", "sa2":
			fmt.Fprintf(&b, `
resource "phobos_service_account" "prn_%[1]s" {
	name                = "prn-%[1]s"
	organization_id     = phobos_organization.org.id
	oidc_trust_policies = [{bound_claims = {"sub" = "prn"}, issuer = "https://prn-test-issuer/"}]
}
`, part)
		case "other_org_sa":
			b.WriteString(`
resource "phobos_service_account" "prn_other_org_sa" {
	name                = "prn-sa"
	organization_id     = phobos_organization.prn_other_org.id
	oidc_trust_policies = [{bound_claims = {"sub" = "prn"}, issuer = "https://prn-test-issuer/"}]
}
`)
		case "agent", "agent2":
			fmt.Fprintf(&b, `
resource "phobos_agent" "prn_%[1]s" {
	name            = "prn-%[1]s"
	organization_id = phobos_organization.org.id
	tags            = ["prn"]
}
`, part)
		case "template", "template2":
			fmt.Fprintf(&b, `
resource "phobos_pipeline_template" "prn_%[1]s" {
	name             = "prn-%[1]s"
	semantic_version = "1.0.0"
	project_id       = phobos_project.prn_project.id
	hcl_data         = %[2]q
}
`, part, testPipelineTemplateHCL("prn"))
		case "project2_template":
			fmt.Fprintf(&b, `
resource "phobos_pipeline_template" "prn_project2_template" {
	name             = "prn-template"
	semantic_version = "1.0.0"
	project_id       = phobos_project.prn_project2.id
	hcl_data         = %q
}
`, testPipelineTemplateHCL("prn"))
		case "lifecycle", "lifecycle2":
			fmt.Fprintf(&b, `
resource "phobos_release_lifecycle" "prn_%[1]s" {
	name            = "prn-%[1]s"
	organization_id = phobos_organization.org.id
	hcl_data        = %[2]q
}
`, part, testLifecycleTemplateHCL("dev"))
		default:
			panic("prnRefBase: unknown part " + part)
		}
	}
	return b.String()
}

// withDependsOn adds depends_on on every other declared resource to the case's resource,
// so a literal PRN reference still orders creation and destruction correctly.
func (c prnRefCase) withDependsOn(ref string) string {
	cfg := c.config(ref)
	var deps []string
	for _, m := range prnRefDeclared.FindAllStringSubmatch(cfg, -1) {
		if addr := m[1] + "." + m[2]; addr != c.resource {
			deps = append(deps, addr)
		}
	}
	i := strings.LastIndex(cfg, "}")
	return cfg[:i] + "\tdepends_on = [" + strings.Join(deps, ", ") + "]\n}" + cfg[i+1:]
}

// prnRefDeclared matches resource headers written on one line, as every config here is.
var prnRefDeclared = regexp.MustCompile(`resource "(phobos_[a-z_]+)" "([a-z0-9_-]+)"`)

func quoted(s string) string { return fmt.Sprintf("%q", s) }

// testPhobosClient returns a client configured as the provider is, from the environment.
func testPhobosClient(ctx context.Context, t *testing.T) *client.Client {
	t.Helper()
	c, err := newPhobosClient(ctx, &providerData{})
	if err != nil {
		t.Fatalf("creating a Phobos client: %v", err)
	}
	return c
}

// prnRefNoUpdateRPC lists the cases whose resource makes no API call on a form switch: a
// Global ID <-> PRN switch is absorbed into state, so those steps must make zero write calls.
// Every other resource runs a normal (no-op) update on a form switch and may call the API.
var prnRefNoUpdateRPC = map[string]bool{
	"AgentAssignmentAgent": true, "AgentAssignmentServiceAccount": true, // phobos_agent_service_account_assignment
	"ReleaseLifecycleOrganization": true, "ReleaseLifecycleProject": true, // phobos_release_lifecycle
}

// TestPRNReferenceMatrix runs every reference attribute through create-with-PRN,
// PRN -> Global ID -> PRN without replacement, and a move to a different object.
func TestPRNReferenceMatrix(t *testing.T) {
	for _, c := range prnRefCases() {
		t.Run(c.name, func(t *testing.T) {
			c, gidValue := c.resolved(t)
			var id string
			calls := newWriteCallLog(t)
			noWrite := prnRefNoUpdateRPC[c.name]
			formSwitchChecks := func(wantAttr resource.TestCheckFunc) resource.TestCheckFunc {
				checks := []resource.TestCheckFunc{testCheckAttrUnchanged(c.resource, "id", &id), wantAttr}
				// A resource with no update call must make no write call on a form switch; one
				// with an update call runs a normal no-op update, so writes are not asserted there.
				if noWrite {
					checks = append(checks, calls.checkNoneSinceMark())
				}
				return resource.ComposeAggregateTestCheckFunc(checks...)
			}
			steps := []resource.TestStep{
				{
					Config: c.withDependsOn(quoted(c.prn)),
					Check: resource.ComposeAggregateTestCheckFunc(
						c.checkRef(c.resource, c.prn),
						testCaptureAttr(c.resource, "id", &id),
						calls.mark(),
					),
				},
				{
					Config: c.withDependsOn(c.gid),
					Check:  formSwitchChecks(c.checkRefGID(c.resource, gidValue)),
				},
				{
					Config: c.withDependsOn(quoted(c.prn)),
					Check:  formSwitchChecks(c.checkRef(c.resource, c.prn)),
				},
			}
			if c.other != "" {
				moved := testCheckAttrChanged(c.resource, "id", &id)
				if c.moveInPlace {
					moved = testCheckAttrUnchanged(c.resource, "id", &id)
				}
				steps = append(steps, resource.TestStep{
					Config: c.withDependsOn(quoted(c.other)),
					Check:  resource.ComposeAggregateTestCheckFunc(moved, c.checkRef(c.resource, c.other)),
				})
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    steps,
			})
		})
	}
}

// TestPRNReferenceServiceAccountGainsScopeReplaces gives a global service account an
// organization. organization_id goes from null to a value, which changes the scope; the API
// cannot change it, so the service account must be replaced.
func TestPRNReferenceServiceAccountGainsScopeReplaces(t *testing.T) {
	var saID string
	cfg := func(scopeLine string) string {
		return prnRefBase() + fmt.Sprintf(`
resource "phobos_service_account" "prn_child" {
	name                = "test-prn-reference-scoped-sa"
	oidc_trust_policies = [{bound_claims = {"sub" = "prn"}, issuer = "https://prn-test-issuer/"}]
	%s
}`, scopeLine)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg(""), Check: testCaptureAttr("phobos_service_account.prn_child", "id", &saID)},
			{
				Config: cfg("organization_id = phobos_organization.org.id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged("phobos_service_account.prn_child", "id", &saID),
					resource.TestCheckResourceAttrPair("phobos_service_account.prn_child", "organization_id",
						"phobos_organization.org", "id"),
				),
			},
		},
	})
}

// testCaptureAttr records an attribute's value from state into dst.
func testCaptureAttr(name, key string, dst *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("resource not found: %s", name)
		}
		*dst = rs.Primary.Attributes[key]
		return nil
	}
}

// testCheckAttrUnchanged fails if the attribute no longer equals the captured value,
// which for an id means the resource was replaced.
func testCheckAttrUnchanged(name, key string, want *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("resource not found: %s", name)
		}
		if got := rs.Primary.Attributes[key]; got != *want {
			return fmt.Errorf("%s.%s changed from %q to %q (resource was replaced)", name, key, *want, got)
		}
		return nil
	}
}

// testCheckAttrChanged fails if the attribute still equals the captured value.
func testCheckAttrChanged(name, key string, previous *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("resource not found: %s", name)
		}
		if got := rs.Primary.Attributes[key]; got == *previous {
			return fmt.Errorf("%s.%s is still %q; expected a replacement", name, key, got)
		}
		return nil
	}
}

// TestPRNReferenceAgentAssignmentAgentGone assigns a service account to an agent named by
// PRN, then deletes the agent outside Terraform. The PRN no longer resolves, so Read must drop
// the assignment from state rather than fail, and the next plan re-creates it.
func TestPRNReferenceAgentAssignmentAgentGone(t *testing.T) {
	agentPRN := prnutil.TypeAgent.Build(prnRefOrgName, "prn-agent")
	cfg := prnRefBase("agent", "sa") + `
resource "phobos_agent_service_account_assignment" "prn_target" {
	agent_id           = "` + agentPRN + `"
	service_account_id = phobos_service_account.prn_sa.id
	depends_on         = [phobos_agent.prn_agent]
}`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				// Delete the agent behind Terraform's back, then refresh and plan.
				PreConfig: func() {
					ctx := context.Background()
					c := testPhobosClient(ctx, t)
					if _, err := c.AgentsClient.DeleteAgent(ctx, &pb.DeleteAgentRequest{Id: agentPRN}); err != nil {
						t.Fatalf("deleting the agent: %v", err)
					}
				},
				Config:             cfg,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// writeCallLog counts the provider's write calls to the Phobos API. The gRPC client logs
// every request at debug level; the test sets Terraform's log for the whole test case to a
// file of its own and reads the "gRPC request" lines back.
type writeCallLog struct {
	path   string
	offset int64
}

// writeMethod matches the gRPC methods that change something in Phobos.
var writeMethod = regexp.MustCompile(`gRPC request: .*method=((?:Create|Update|Delete|Set|Assign|Remove|Unassign|Patch|Upload)[A-Za-z]+)`)

func newWriteCallLog(t *testing.T) *writeCallLog {
	t.Helper()
	p := t.TempDir() + "/terraform.log"
	t.Setenv("TF_ACC_LOG_PATH", p)
	t.Setenv("TF_LOG_PROVIDER", "DEBUG")
	return &writeCallLog{path: p}
}

// mark remembers how far the log has been read, so the next check sees only later steps.
func (l *writeCallLog) mark() resource.TestCheckFunc {
	return func(*terraform.State) error {
		st, err := os.Stat(l.path)
		if err != nil {
			return fmt.Errorf("reading the Terraform log: %w", err)
		}
		l.offset = st.Size()
		return nil
	}
}

// checkNoneSinceMark fails if any write call was made since the last mark, then marks again.
func (l *writeCallLog) checkNoneSinceMark() resource.TestCheckFunc {
	return func(_ *terraform.State) error {
		b, err := os.ReadFile(l.path)
		if err != nil {
			return fmt.Errorf("reading the Terraform log: %w", err)
		}
		var writes []string
		for _, m := range writeMethod.FindAllSubmatch(b[l.offset:], -1) {
			writes = append(writes, string(m[1]))
		}
		l.offset = int64(len(b))
		if len(writes) > 0 {
			return fmt.Errorf("a form-only change made API write calls: %v", writes)
		}
		return nil
	}
}

// TestPRNReferenceFormSwitchWithRemoval switches organization_id between forms in the same
// apply that removes the description. The provider must run the normal update rather than
// skip it: the description must be cleared. A later form switch with the description still
// unset also runs the normal update and changes nothing.
func TestPRNReferenceFormSwitchWithRemoval(t *testing.T) {
	var id string
	cfg := func(orgRef, descLine string) string {
		return prnRefBase() + fmt.Sprintf(`
resource "phobos_agent" "prn_target" {
	name            = "prn-target"
	organization_id = %s
	tags            = ["prn"]
	%s
	depends_on = [phobos_organization.org]
}`, orgRef, descLine)
	}
	orgPRN := prnutil.TypeOrganization.Build(prnRefOrgName)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("phobos_organization.org.id", `description = "to be removed"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCaptureAttr("phobos_agent.prn_target", "id", &id),
					resource.TestCheckResourceAttr("phobos_agent.prn_target", "description", "to be removed"),
				),
			},
			{
				Config: cfg(quoted(orgPRN), ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_agent.prn_target", "id", &id),
					resource.TestCheckResourceAttr("phobos_agent.prn_target", "organization_id", orgPRN),
					resource.TestCheckResourceAttr("phobos_agent.prn_target", "description", ""),
				),
			},
			{
				Config: cfg("phobos_organization.org.id", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_agent.prn_target", "id", &id),
					resource.TestCheckResourceAttrPair("phobos_agent.prn_target", "organization_id",
						"phobos_organization.org", "id"),
					resource.TestCheckResourceAttr("phobos_agent.prn_target", "description", ""),
				),
			},
		},
	})
}

// prnRefImportIDs gives the import ID form for each matrix case that is not imported by its
// own id.
var prnRefImportIDs = map[string]func(map[string]string) string{
	"AgentAssignmentAgent":          func(a map[string]string) string { return a["agent_id"] + "/" + a["service_account_id"] },
	"AgentAssignmentServiceAccount": func(a map[string]string) string { return a["agent_id"] + "/" + a["service_account_id"] },
}

func prnRefImportID(c prnRefCase) func(map[string]string) string {
	if f, ok := prnRefImportIDs[c.name]; ok {
		return f
	}
	return func(a map[string]string) string { return a["id"] }
}

// TestPRNReferenceAfterImport covers the import case: an object imported by ID has its
// reference stored as a Global ID. A configuration that then uses the PRN of the same
// object must be an in-place update with no replacement.
//
// The object is created by Terraform under one address and imported into a second one,
// which keeps the test on the import blocks of Terraform 1.0. Only the imported copy then
// switches to the PRN. Teardown deletes the object twice; every Delete ignores NotFound.
func TestPRNReferenceAfterImport(t *testing.T) {
	for _, c := range prnRefCases() {
		importID := prnRefImportID(c)
		t.Run(c.name, func(t *testing.T) {
			c, gidValue := c.resolved(t)
			var impID, impStateID string
			calls := newWriteCallLog(t)
			noWrite := prnRefNoUpdateRPC[c.name]
			kind, name := splitAddr(c.resource)
			imported := kind + ".prn_import"
			// twice declares the resource under its own address and again as prn_import, the
			// latter with the reference set to impRef.
			twice := func(ref, impRef string) string {
				own := c.withDependsOn(ref)
				block := c.withDependsOn(impRef)
				block = block[strings.Index(block, `resource "`+kind+`" "`+name+`"`):]
				return own + "\n" + strings.Replace(block, `"`+name+`"`, `"prn_import"`, 1)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: c.withDependsOn(c.gid),
						Check: func(s *terraform.State) error {
							impID = importID(s.RootModule().Resources[c.resource].Primary.Attributes)
							return nil
						},
					},
					{
						Config:             twice(c.gid, c.gid),
						ResourceName:       imported,
						ImportState:        true,
						ImportStatePersist: true,
						ImportStateIdFunc:  func(*terraform.State) (string, error) { return impID, nil },
					},
					{
						Config: twice(c.gid, c.gid),
						Check: resource.ComposeAggregateTestCheckFunc(
							c.checkRefGID(imported, gidValue),
							testCaptureAttr(imported, "id", &impStateID),
							calls.mark(),
						),
					},
					{
						Config: twice(c.gid, quoted(c.prn)),
						Check: func() resource.TestCheckFunc {
							// Unchanged id = no replacement. (The assignment resource mints a fresh id on
							// import, so the comparison is with the imported copy, not the original.)
							checks := []resource.TestCheckFunc{
								testCheckAttrUnchanged(imported, "id", &impStateID),
								c.checkRef(imported, c.prn),
							}
							// Only resources with no update call absorb a form switch without an API call.
							if noWrite {
								checks = append(checks, calls.checkNoneSinceMark())
							}
							return resource.ComposeAggregateTestCheckFunc(checks...)
						}(),
					},
				},
			})
		})
	}
}

func splitAddr(addr string) (kind, name string) {
	i := strings.Index(addr, ".")
	return addr[:i], addr[i+1:]
}
