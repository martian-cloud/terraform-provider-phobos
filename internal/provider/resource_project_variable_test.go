package provider

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestProjectVariable(t *testing.T) {
	var id, projectID string
	orgName := "tpc-pv-org"
	projectName := "tpc-pv-project"
	addr := "phobos_project_variable.v"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create a deployment variable with no environment scope: it applies to all environments.
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"region", "eu-west-1", "DEPLOYMENT", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "key", "region"),
					resource.TestCheckResourceAttr(addr, "value", "eu-west-1"),
					resource.TestCheckResourceAttr(addr, "pipeline_type", "DEPLOYMENT"),
					resource.TestCheckResourceAttr(addr, "environment_scope", "*"),
					resource.TestCheckResourceAttrPair(addr, "project_id", "phobos_project.p", "id"),
					testCaptureAttr("phobos_project.p", "id", &projectID),
					testCaptureAttr(addr, "id", &id),
					testCheckProjectVariableID(addr, &projectID, "DEPLOYMENT:*:region"),
				),
			},

			// Import the state by ID.
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Change the value and switch project_id to the project's PRN: updated in place, and
			// the ID does not change although the variable's own ID does.
			{
				Config: testProjectVariableConfiguration(orgName, projectName,
					`"prn:project:`+orgName+`/`+projectName+`"`, "region", "us-east-1", "DEPLOYMENT", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "value", "us-east-1"),
					resource.TestCheckResourceAttr(addr, "project_id", "prn:project:"+orgName+"/"+projectName),
				),
			},

			// Scope it to one environment: a replacement, with a new ID.
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"region", "us-east-1", "DEPLOYMENT", `environment_scope = "prod"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					testCaptureAttr(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "environment_scope", "prod"),
					testCheckProjectVariableID(addr, &projectID, "DEPLOYMENT:prod:region"),
				),
			},

			// Remove the environment scope: back to all environments, again a replacement.
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"region", "us-east-1", "DEPLOYMENT", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					testCaptureAttr(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "environment_scope", "*"),
				),
			},

			// Rename the key: a replacement.
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"aws-region", "us-east-1", "DEPLOYMENT", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					testCaptureAttr(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "key", "aws-region"),
				),
			},

			// Make it a runbook variable: a replacement, with no environment scope.
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"aws-region", "us-east-1", "RUNBOOK", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged(addr, "id", &id),
					resource.TestCheckResourceAttr(addr, "pipeline_type", "RUNBOOK"),
					resource.TestCheckResourceAttr(addr, "environment_scope", ""),
					testCheckProjectVariableID(addr, &projectID, "RUNBOOK::aws-region"),
				),
			},

			// Import the runbook variable by ID.
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestProjectVariableParallel creates, updates and destroys several variables of one project
// in the same apply. Terraform runs them in parallel; without the per-project lock the
// writes collide on the variable set revision and fail with AlreadyExists.
func TestProjectVariableParallel(t *testing.T) {
	orgName := "tpc-pvp-org"
	projectName := "tpc-pvp-project"
	keys := []string{"a1", "a2", "a3", "a4", "a5"}

	check := func(suffix string) resource.TestCheckFunc {
		var checks []resource.TestCheckFunc
		for _, k := range keys {
			checks = append(checks, resource.TestCheckResourceAttr(
				"phobos_project_variable."+k, "value", k+suffix))
		}
		return resource.ComposeAggregateTestCheckFunc(checks...)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: testProjectVariableParallelConfiguration(orgName, projectName, keys, "-one"), Check: check("-one")},
			{Config: testProjectVariableParallelConfiguration(orgName, projectName, keys, "-two"), Check: check("-two")},
			// Destroy should be covered automatically by TestCase, also in parallel.
		},
	})
}

// TestProjectVariableInvalid checks that rule violations fail at plan.
func TestProjectVariableInvalid(t *testing.T) {
	orgName := "tpc-pvi-org"
	projectName := "tpc-pvi-project"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"AWS_REGION", "x", "DEPLOYMENT", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid project variable key`),
			},
			{
				Config: testProjectVariableConfiguration(orgName, projectName, "phobos_project.p.id",
					"region", "x", "RUNBOOK", `environment_scope = "*"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid environment scope`),
			},
		},
	})
}

func testProjectVariableConfiguration(orgName, projectName, projectID, key, value, pipelineType, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_project_variable" "v" {
	project_id    = %s
	key           = "%s"
	value         = "%s"
	pipeline_type = "%s"
	%s
}
`, createOrganization(orgName, "a test organization"), projectName, projectID, key, value, pipelineType, extra)
}

func testProjectVariableParallelConfiguration(orgName, projectName string, keys []string, suffix string) string {
	// One resource block per variable: the SDK test checks cannot address for_each instances.
	var variables strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&variables, `
resource "phobos_project_variable" "%[1]s" {
	project_id    = phobos_project.p.id
	key           = "%[1]s"
	value         = "%[1]s%[2]s"
	pipeline_type = "DEPLOYMENT"
}
`, k, suffix)
	}
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}
%s`, createOrganization(orgName, "a test organization"), projectName, variables.String())
}

// testCheckProjectVariableID checks that the resource ID is the project's ID followed by fqn.
func testCheckProjectVariableID(name string, projectID *string, fqn string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		return resource.TestCheckResourceAttr(name, "id", *projectID+"/"+fqn)(s)
	}
}

func TestValidateProjectVariable(t *testing.T) {
	s := types.StringValue
	unknown, null := types.StringUnknown(), types.StringNull()
	model := func(key, value, pipelineType, scope types.String) ProjectVariableModel {
		return ProjectVariableModel{Key: key, Value: value, PipelineType: pipelineType, EnvironmentScope: scope}
	}
	for _, tc := range []struct {
		name   string
		config ProjectVariableModel
		want   []string // attribute paths with an error
	}{
		{"deployment, all environments", model(s("region"), s("x"), s("DEPLOYMENT"), s("*")), nil},
		{"deployment, one environment", model(s("region"), s("x"), s("DEPLOYMENT"), s("prod")), nil},
		{"deployment, scope unset", model(s("region"), s("x"), s("DEPLOYMENT"), null), nil},
		{"deployment, empty scope", model(s("region"), s("x"), s("DEPLOYMENT"), s("")), []string{"environment_scope"}},
		{"deployment, invalid environment name", model(s("region"), s("x"), s("DEPLOYMENT"), s("Prod")), []string{"environment_scope"}},
		{"runbook, scope unset", model(s("region"), s("x"), s("RUNBOOK"), null), nil},
		{"runbook, empty scope", model(s("region"), s("x"), s("RUNBOOK"), s("")), nil},
		{"runbook, a scope", model(s("region"), s("x"), s("RUNBOOK"), s("*")), []string{"environment_scope"}},
		{"invalid pipeline type", model(s("region"), s("x"), s("NESTED"), null), []string{"pipeline_type"}},
		{"uppercase key", model(s("AWS_REGION"), s("x"), s("RUNBOOK"), null), []string{"key"}},
		{"key with a trailing underscore", model(s("region_"), s("x"), s("RUNBOOK"), null), []string{"key"}},
		{"key of 65 characters", model(s(strings.Repeat("a", 65)), s("x"), s("RUNBOOK"), null), []string{"key"}},
		{"key of 64 characters", model(s(strings.Repeat("a", 64)), s("x"), s("RUNBOOK"), null), nil},
		{"value of 5000 characters", model(s("k"), s(strings.Repeat("v", 5000)), s("RUNBOOK"), null), nil},
		{"value of 5001 characters", model(s("k"), s(strings.Repeat("v", 5001)), s("RUNBOOK"), null), []string{"value"}},
		{"unknown values are skipped", model(unknown, unknown, unknown, unknown), nil},
		{"unknown pipeline type skips the scope", model(s("k"), s("x"), unknown, s("*")), nil},
		{"unknown scope", model(s("k"), s("x"), s("DEPLOYMENT"), unknown), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, e := range validateProjectVariable(tc.config) {
				got = append(got, e.path.String())
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("errors on %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseProjectVariableID(t *testing.T) {
	for _, tc := range []struct {
		id                            string
		project, pipeline, scope, key string
		wantErr                       bool
	}{
		{id: "P1/DEPLOYMENT:*:region", project: "P1", pipeline: "DEPLOYMENT", scope: "*", key: "region"},
		{id: "P1/DEPLOYMENT:prod:region", project: "P1", pipeline: "DEPLOYMENT", scope: "prod", key: "region"},
		{id: "P1/RUNBOOK::region", project: "P1", pipeline: "RUNBOOK", scope: "", key: "region"},
		{id: "P1", wantErr: true},
		{id: "/DEPLOYMENT:*:region", wantErr: true},
		{id: "P1/", wantErr: true},
		{id: "P1/DEPLOYMENT:*", wantErr: true},
		{id: "P1/DEPLOYMENT:*:", wantErr: true},
		{id: "P1/NESTED:*:region", wantErr: true},
		{id: "prn:project:org/proj/DEPLOYMENT:*:region", wantErr: true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			project, pipeline, scope, key, err := parseProjectVariableID(tc.id)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %q %q %q %q", project, pipeline, scope, key)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if project != tc.project || pipeline != tc.pipeline || scope != tc.scope || key != tc.key {
				t.Fatalf("got %q %q %q %q", project, pipeline, scope, key)
			}
			if back := projectVariableID(project, pipeline, scope, key); back != tc.id {
				t.Fatalf("projectVariableID = %q, want %q", back, tc.id)
			}
		})
	}
}

func TestDefaultEnvironmentScope(t *testing.T) {
	if got := defaultEnvironmentScope("DEPLOYMENT"); got != "*" {
		t.Fatalf("DEPLOYMENT: got %q", got)
	}
	if got := defaultEnvironmentScope("RUNBOOK"); got != "" {
		t.Fatalf("RUNBOOK: got %q", got)
	}
}

// TestLockProjectVariables checks that writes to one project never overlap and writes to
// different projects do not wait for each other.
func TestLockProjectVariables(t *testing.T) {
	var inside, maxInside atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			unlock := lockProjectVariables("same-project")
			defer unlock()
			n := inside.Add(1)
			for {
				m := maxInside.Load()
				if n <= m || maxInside.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			inside.Add(-1)
		})
	}
	wg.Wait()
	if got := maxInside.Load(); got != 1 {
		t.Fatalf("%d writes to one project overlapped", got)
	}

	unlock := lockProjectVariables("project-a")
	defer unlock()
	done := make(chan struct{})
	go func() {
		lockProjectVariables("project-b")()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a lock on one project blocked another project")
	}
}
