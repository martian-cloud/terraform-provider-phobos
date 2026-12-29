package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

func TestAgent(t *testing.T) {
	const addr = "phobos_agent.a"
	var id string
	orgName := "test-agent-org"
	createName := "test-agent"
	createDescription := "this is test-agent, a test agent"
	updatedDescription := "this is an updated description for test-agent, a test agent"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back an agent with tags and the defaults.
			{
				Config: testAgentConfiguration(orgName, createName, "phobos_organization.org.id", `
	description = "`+createDescription+`"
	tags        = ["alpha", "beta"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", createName),
					resource.TestCheckResourceAttr(addr, "description", createDescription),
					resource.TestCheckResourceAttrPair(addr, "organization_id", "phobos_organization.org", "id"),
					resource.TestCheckResourceAttr(addr, "disabled", "false"),
					resource.TestCheckResourceAttr(addr, "run_untagged_jobs", "false"),
					resource.TestCheckResourceAttr(addr, "job_limit", "0"),
					resource.TestCheckResourceAttr(addr, "tags.#", "2"),
					resource.TestCheckTypeSetElemAttr(addr, "tags.*", "alpha"),
					resource.TestCheckTypeSetElemAttr(addr, "tags.*", "beta"),
					resource.TestCheckResourceAttrSet(addr, "id"),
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
				ImportStateId:     "prn:agent:" + orgName + "/" + createName,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update every updatable attribute, change the tags, and switch organization_id to the
			// organization's PRN: the agent is updated in place.
			{
				Config: testAgentConfiguration(orgName, createName, `"prn:organization:`+orgName+`"`, `
	description       = "`+updatedDescription+`"
	disabled          = true
	run_untagged_jobs = true
	job_limit         = 5
	tags              = ["gamma"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", updatedDescription),
					resource.TestCheckResourceAttr(addr, "organization_id", "prn:organization:"+orgName),
					resource.TestCheckResourceAttr(addr, "disabled", "true"),
					resource.TestCheckResourceAttr(addr, "run_untagged_jobs", "true"),
					resource.TestCheckResourceAttr(addr, "job_limit", "5"),
					resource.TestCheckResourceAttr(addr, "tags.#", "1"),
					resource.TestCheckTypeSetElemAttr(addr, "tags.*", "gamma"),
				),
			},

			// Remove every optional attribute except run_untagged_jobs, which an agent without tags
			// needs: they go back to their defaults in place, and the tags are cleared.
			{
				Config: testAgentConfiguration(orgName, createName, "phobos_organization.org.id", `
	run_untagged_jobs = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "description", ""),
					resource.TestCheckResourceAttr(addr, "disabled", "false"),
					resource.TestCheckResourceAttr(addr, "job_limit", "0"),
					resource.TestCheckResourceAttr(addr, "tags.#", "0"),
				),
			},

			// Rename the agent: it is replaced.
			{
				Config: testAgentConfiguration(orgName, createName+"-renamed", "phobos_organization.org.id", `
	run_untagged_jobs = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "name", createName+"-renamed"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestAgentWithoutTagsFailsAtPlan checks that an agent with only name and organization_id fails
// at plan with the provider's message, before anything is created.
func TestAgentWithoutTagsFailsAtPlan(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      testAgentConfiguration("test-agent-plan-org", "test-agent-no-tags", "phobos_organization.org.id", ""),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Agent has no way to claim jobs`),
		}},
	})
}

// TestAgentValidateConfig checks the plan-time rules; a value unknown until apply is not checked.
func TestAgentValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &agentResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	tagsType := tftypes.Set{ElementType: tftypes.String}

	set := func(v ...string) tftypes.Value {
		vals := make([]tftypes.Value, len(v))
		for i, s := range v {
			vals[i] = tftypes.NewValue(tftypes.String, s)
		}
		return tftypes.NewValue(tagsType, vals)
	}
	manyTags := make([]string, maximumAgentTags+1)
	for i := range manyTags {
		manyTags[i] = fmt.Sprintf("t%d", i)
	}
	null := tftypes.NewValue(tagsType, nil)
	unknownTags := tftypes.NewValue(tagsType, tftypes.UnknownValue)
	b := func(v bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, v) }
	nullBool := tftypes.NewValue(tftypes.Bool, nil)
	unknownBool := tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
	n := func(v int64) tftypes.Value { return tftypes.NewValue(tftypes.Number, v) }
	nullNumber := tftypes.NewValue(tftypes.Number, nil)

	for _, tc := range []struct {
		name      string
		tags, rut tftypes.Value
		jobLimit  tftypes.Value
		wantError string
	}{
		{"both unset", null, nullBool, nullNumber, "no way to claim jobs"},
		{"empty tags, run_untagged_jobs false", set(), b(false), nullNumber, "no way to claim jobs"},
		{"empty tags, run_untagged_jobs true", set(), b(true), nullNumber, ""},
		{"unset tags, run_untagged_jobs true", null, b(true), nullNumber, ""},
		{"a tag, run_untagged_jobs unset", set("a"), nullBool, nullNumber, ""},
		{"tags unknown", unknownTags, nullBool, nullNumber, ""},
		{"run_untagged_jobs unknown", null, unknownBool, nullNumber, ""},
		{"20 tags", set(manyTags[:maximumAgentTags]...), nullBool, nullNumber, ""},
		{"21 tags", set(manyTags...), nullBool, nullNumber, "at most 20 tags"},
		{"50-character tag", set(strings.Repeat("a", maximumAgentTagLength)), nullBool, nullNumber, ""},
		{"51-character tag", set(strings.Repeat("a", maximumAgentTagLength+1)), nullBool, nullNumber, "longer than 50"},
		{"job limit 0", set("a"), nullBool, n(0), ""},
		{"negative job limit", set("a"), nullBool, n(-1), "between 0"},
		{"job limit over int32", set("a"), nullBool, n(1 << 31), "between 0"},
		{"job limit unknown", set("a"), nullBool, tftypes.NewValue(tftypes.Number, tftypes.UnknownValue), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["name"] = tftypes.NewValue(tftypes.String, "a")
			vals["organization_id"] = tftypes.NewValue(tftypes.String, "prn:organization:o")
			vals["tags"] = tc.tags
			vals["run_untagged_jobs"] = tc.rut
			vals["job_limit"] = tc.jobLimit
			req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
			resp := &fwresource.ValidateConfigResponse{}
			r.ValidateConfig(ctx, req, resp)
			if got, want := resp.Diagnostics.HasError(), tc.wantError != ""; got != want {
				t.Fatalf("HasError = %v, want %v: %v", got, want, resp.Diagnostics)
			}
			if tc.wantError != "" && !strings.Contains(fmt.Sprint(resp.Diagnostics), tc.wantError) {
				t.Fatalf("diagnostics %v do not mention %q", resp.Diagnostics, tc.wantError)
			}
		})
	}
}

func testAgentConfiguration(orgName, name, organizationID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_agent" "a" {
	name            = "%s"
	organization_id = %s
	%s
}
`, createOrganization(orgName, "a test organization"), name, organizationID, extra)
}
