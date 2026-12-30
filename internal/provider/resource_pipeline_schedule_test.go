package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestPipelineSchedule(t *testing.T) {
	var id string
	orgName := "test-pipeline-schedule-org"
	projectName := "test-pipeline-schedule-project"
	projectPRN := "prn:project:" + orgName + "/" + projectName
	templatePRN := "prn:pipeline_template:" + orgName + "/" + projectName + "/test-pipeline-schedule-template/1.0.0"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create a disabled cron schedule with a variable. It runs on 1 January only.
			{
				Config: testPipelineScheduleConfiguration(orgName, projectName, "phobos_project.p.id",
					"phobos_pipeline_template.pt.id", `
	description     = "a test schedule"
	pipeline_type   = "RUNBOOK"
	cron_expression = "0 0 1 1 *"
	enabled         = false
	variables = [
		{ key = "x", value = "one", category = "HCL" },
	]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "name", "test-pipeline-schedule"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "description", "a test schedule"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "pipeline_type", "RUNBOOK"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "cron_expression", "0 0 1 1 *"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "cron_timezone"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "scheduled_at"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "environment_name"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "enabled", "false"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "status", "SCHEDULED"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "variables.#", "1"),
					resource.TestCheckTypeSetElemNestedAttrs("phobos_pipeline_schedule.ps", "variables.*",
						map[string]string{"key": "x", "value": "one", "category": "HCL"}),
					resource.TestCheckResourceAttrPair("phobos_pipeline_schedule.ps", "project_id", "phobos_project.p", "id"),
					resource.TestCheckResourceAttrPair("phobos_pipeline_schedule.ps", "pipeline_template_id",
						"phobos_pipeline_template.pt", "id"),
					testCaptureAttr("phobos_pipeline_schedule.ps", "id", &id),
				),
			},

			// Import the state by ID, then by PRN.
			{
				ResourceName:      "phobos_pipeline_schedule.ps",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName: "phobos_pipeline_schedule.ps",
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					return "prn:pipeline_schedule:" + orgName + "/" + projectName + "/" +
						s.RootModule().Resources["phobos_pipeline_schedule.ps"].Primary.ID, nil
				},
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update the description, time zone, variables and enabled, and switch the references to
			// PRNs: the schedule is updated in place.
			{
				Config: testPipelineScheduleConfiguration(orgName, projectName, `"`+projectPRN+`"`, `"`+templatePRN+`"`, `
	description     = "an updated test schedule"
	pipeline_type   = "RUNBOOK"
	cron_expression = "0 0 1 1 *"
	cron_timezone   = "Europe/Warsaw"
	variables = [
		{ key = "x", value = "two", category = "HCL" },
		{ key = "Y", value = "three", category = "ENVIRONMENT" },
	]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_pipeline_schedule.ps", "id", &id),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "description", "an updated test schedule"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "cron_timezone", "Europe/Warsaw"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "enabled", "true"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "variables.#", "2"),
					resource.TestCheckTypeSetElemNestedAttrs("phobos_pipeline_schedule.ps", "variables.*",
						map[string]string{"key": "x", "value": "two", "category": "HCL"}),
					resource.TestCheckTypeSetElemNestedAttrs("phobos_pipeline_schedule.ps", "variables.*",
						map[string]string{"key": "Y", "value": "three", "category": "ENVIRONMENT"}),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "project_id", projectPRN),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "pipeline_template_id", templatePRN),
				),
			},

			// Switch to a one-time deployment schedule: in place, and scheduled_at keeps its offset.
			{
				Config: testPipelineScheduleConfiguration(orgName, projectName, "phobos_project.p.id",
					"phobos_pipeline_template.pt.id", `
	pipeline_type    = "DEPLOYMENT"
	environment_name = "dev"
	scheduled_at     = "2099-01-01T10:00:00+01:00"
	enabled          = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_pipeline_schedule.ps", "id", &id),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "pipeline_type", "DEPLOYMENT"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "environment_name", "dev"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "scheduled_at", "2099-01-01T10:00:00+01:00"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "cron_expression"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "cron_timezone"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "description", ""),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "variables.#", "0"),
				),
			},

			// Back to a cron runbook with only the required attributes: the optional ones are cleared.
			{
				Config: testPipelineScheduleConfiguration(orgName, projectName, "phobos_project.p.id",
					"phobos_pipeline_template.pt.id", `
	pipeline_type   = "RUNBOOK"
	cron_expression = "0 0 1 1 *"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_pipeline_schedule.ps", "id", &id),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "environment_name"),
					resource.TestCheckNoResourceAttr("phobos_pipeline_schedule.ps", "scheduled_at"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "enabled", "true"),
					resource.TestCheckResourceAttr("phobos_pipeline_schedule.ps", "variables.#", "0"),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestPipelineScheduleTooOftenFailsAtPlan checks a schedule that Phobos would refuse fails at
// plan, before anything is created.
func TestPipelineScheduleTooOftenFailsAtPlan(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: testPipelineScheduleConfiguration("test-pipeline-schedule-plan-org", "test-pipeline-schedule-plan-project", "phobos_project.p.id",
				"phobos_pipeline_template.pt.id", `
	pipeline_type   = "RUNBOOK"
	cron_expression = "*/5 * * * *"`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Invalid cron expression`),
		}},
	})
}

func testPipelineScheduleConfiguration(orgName, projectName, projectID, templateID, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_pipeline_template" "pt" {
	project_id       = phobos_project.p.id
	name             = "test-pipeline-schedule-template"
	semantic_version = "1.0.0"
	hcl_data         = %q
}

resource "phobos_pipeline_schedule" "ps" {
	project_id           = %s
	name                 = "test-pipeline-schedule"
	pipeline_template_id = %s
	%s
}
`, createOrganization(orgName, "a test organization"), projectName,
		testPipelineTemplateHCL("hi")+"variable \"x\" {\n  default = \"\"\n}\n", projectID, templateID, extra)
}

// TestValidatePipelineSchedule checks the plan-time rules taken from Phobos's pipeline
// schedule model. A value unknown until apply is not checked; the enums, the name and the
// description are left to their attribute validators.
func TestValidatePipelineSchedule(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s := types.StringValue
	null := types.StringNull()
	unknown := types.StringUnknown()
	vars := func(categories ...string) types.Set {
		elements := []attr.Value{}
		for i, c := range categories {
			elements = append(elements, types.ObjectValueMust(pipelineScheduleVariableType.AttrTypes, map[string]attr.Value{
				"key": s(fmt.Sprintf("k%d", i)), "value": s("v"), "category": s(c),
			}))
		}
		return types.SetValueMust(pipelineScheduleVariableType, elements)
	}
	base := func(mod func(m *PipelineScheduleModel)) PipelineScheduleModel {
		m := PipelineScheduleModel{
			Name: s("s1"), Description: s(""), PipelineType: s("RUNBOOK"), EnvironmentName: null,
			CronExpression: s("0 * * * *"), CronTimezone: null, ScheduledAt: null,
			Variables: vars("HCL", "ENVIRONMENT"),
		}
		mod(&m)
		return m
	}

	for _, tc := range []struct {
		name      string
		model     PipelineScheduleModel
		wantError bool
	}{
		{"cron runbook", base(func(*PipelineScheduleModel) {}), false},
		{"cron with time zone", base(func(m *PipelineScheduleModel) { m.CronTimezone = s("Europe/Warsaw") }), false},
		{"one-time", base(func(m *PipelineScheduleModel) {
			m.CronExpression, m.ScheduledAt = null, s("2030-01-01T09:00:00+01:00")
		}), false},
		{"deployment", base(func(m *PipelineScheduleModel) {
			m.PipelineType, m.EnvironmentName = s("DEPLOYMENT"), s("dev")
		}), false},
		{"deployment without environment", base(func(m *PipelineScheduleModel) { m.PipelineType = s("DEPLOYMENT") }), true},
		{"runbook with environment", base(func(m *PipelineScheduleModel) { m.EnvironmentName = s("dev") }), true},
		{"invalid type left to the type validator", base(func(m *PipelineScheduleModel) {
			m.PipelineType = s("RELEASE_LIFECYCLE")
		}), false},
		{"both schedule types", base(func(m *PipelineScheduleModel) { m.ScheduledAt = s("2030-01-01T09:00:00Z") }), true},
		{"no schedule type", base(func(m *PipelineScheduleModel) { m.CronExpression = null }), true},
		{"time zone without cron", base(func(m *PipelineScheduleModel) {
			m.CronExpression, m.ScheduledAt, m.CronTimezone = null, s("2030-01-01T09:00:00Z"), s("UTC")
		}), true},
		{"invalid cron", base(func(m *PipelineScheduleModel) { m.CronExpression = s("not cron") }), true},
		{"cron too often", base(func(m *PipelineScheduleModel) { m.CronExpression = s("*/5 * * * *") }), true},
		{"invalid time zone", base(func(m *PipelineScheduleModel) { m.CronTimezone = s("Mars/Olympus") }), true},
		{"invalid scheduled_at", base(func(m *PipelineScheduleModel) {
			m.CronExpression, m.ScheduledAt = null, s("2030-01-01 09:00")
		}), true},
		{"empty time zone", base(func(m *PipelineScheduleModel) { m.CronTimezone = s("") }), false},
		{"empty time zone without cron", base(func(m *PipelineScheduleModel) {
			m.CronExpression, m.ScheduledAt, m.CronTimezone = null, s("2030-01-01T09:00:00Z"), s("")
		}), false},
		{"unknown values", base(func(m *PipelineScheduleModel) {
			m.Name, m.PipelineType, m.CronExpression, m.ScheduledAt = unknown, unknown, unknown, unknown
			m.Variables = types.SetUnknown(pipelineScheduleVariableType)
		}), false},
		{"environment unknown", base(func(m *PipelineScheduleModel) {
			m.PipelineType, m.EnvironmentName = s("DEPLOYMENT"), unknown
		}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Diagnostics
			validatePipelineSchedule(tc.model, now, &diags)
			if got := diags.HasError(); got != tc.wantError {
				t.Fatalf("HasError = %v, want %v: %v", got, tc.wantError, diags)
			}
		})
	}
}

func TestKeepEmptyTimezone(t *testing.T) {
	empty, zone := "", "Europe/Warsaw"
	for _, tc := range []struct {
		name  string
		prior types.String
		api   *string
		want  types.String
	}{
		{"empty kept while the API has none", types.StringValue(""), nil, types.StringValue("")},
		{"empty kept while the API has empty", types.StringValue(""), &empty, types.StringValue("")},
		{"null while the API has none", types.StringNull(), nil, types.StringNull()},
		{"null while the API has empty", types.StringNull(), &empty, types.StringNull()},
		{"API zone taken", types.StringValue(""), &zone, types.StringValue(zone)},
		{"API zone replaces another", types.StringValue("UTC"), &zone, types.StringValue(zone)},
		{"removed in the API", types.StringValue(zone), nil, types.StringNull()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepEmptyTimezone(tc.prior, tc.api); !got.Equal(tc.want) {
				t.Fatalf("keepEmptyTimezone(%v, %v) = %v, want %v", tc.prior, tc.api, got, tc.want)
			}
		})
	}
}

// TestKeepOrRefreshTime checks scheduled_at keeps the configured text while it names the same
// second, and takes the API's time in UTC otherwise.
func TestKeepOrRefreshTime(t *testing.T) {
	api := timestamppb.New(time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC))
	for _, tc := range []struct {
		name   string
		stored types.String
		api    *timestamppb.Timestamp
		want   types.String
	}{
		{"same instant, other offset", types.StringValue("2030-01-01T10:00:00+01:00"), api, types.StringValue("2030-01-01T10:00:00+01:00")},
		{"same instant with fraction", types.StringValue("2030-01-01T09:00:00.5Z"), api, types.StringValue("2030-01-01T09:00:00.5Z")},
		{"other instant", types.StringValue("2030-01-01T10:00:00Z"), api, types.StringValue("2030-01-01T09:00:00Z")},
		{"nothing stored", types.StringNull(), api, types.StringValue("2030-01-01T09:00:00Z")},
		{"none in the API", types.StringValue("2030-01-01T09:00:00Z"), nil, types.StringNull()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepOrRefreshTime(tc.stored, tc.api); !got.Equal(tc.want) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// TestKeepEnabledIfCompleted checks a completed schedule, which Phobos disables, keeps the
// stored enabled value, and any other schedule takes the API's.
func TestKeepEnabledIfCompleted(t *testing.T) {
	completed := &pb.PipelineSchedule{Status: pb.PipelineScheduleStatus_COMPLETED, Enabled: false}
	scheduled := &pb.PipelineSchedule{Status: pb.PipelineScheduleStatus_SCHEDULED, Enabled: false}
	for _, tc := range []struct {
		name   string
		stored types.Bool
		found  *pb.PipelineSchedule
		want   types.Bool
	}{
		{"completed keeps true", types.BoolValue(true), completed, types.BoolValue(true)},
		{"completed after import", types.BoolNull(), completed, types.BoolValue(false)},
		{"scheduled takes the API's", types.BoolValue(true), scheduled, types.BoolValue(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepEnabledIfCompleted(tc.stored, tc.found); !got.Equal(tc.want) {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// TestScheduleVariablesRoundTrip checks the variables convert to the proto list and back, an
// empty set becoming a non-nil empty list, so an update clears the variables.
func TestScheduleVariablesRoundTrip(t *testing.T) {
	ctx := context.Background()
	empty, diags := fromPBScheduleVariables(nil)
	if diags.HasError() || empty.IsNull() || len(empty.Elements()) != 0 {
		t.Fatalf("no variables: got %s, %v", empty, diags)
	}
	list, diags := toPBScheduleVariables(ctx, empty)
	if diags.HasError() || list == nil || len(list) != 0 {
		t.Fatalf("empty set: got %v, %v", list, diags)
	}

	in := []*pb.PipelineScheduleVariable{
		{Key: "a", Value: "1", Category: pb.PipelineScheduleVariableCategory_HCL},
		{Key: "B", Value: "2", Category: pb.PipelineScheduleVariableCategory_ENVIRONMENT},
	}
	set, diags := fromPBScheduleVariables(in)
	if diags.HasError() {
		t.Fatal(diags)
	}
	out, diags := toPBScheduleVariables(ctx, set)
	if diags.HasError() || len(out) != len(in) {
		t.Fatalf("got %v, %v", out, diags)
	}
	got := map[string]*pb.PipelineScheduleVariable{}
	for _, v := range out {
		got[v.Key] = v
	}
	for _, v := range in {
		if g := got[v.Key]; g == nil || g.Value != v.Value || g.Category != v.Category {
			t.Fatalf("variable %s: got %v, want %v", v.Key, g, v)
		}
	}
}
