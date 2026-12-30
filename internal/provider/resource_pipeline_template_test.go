package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
)

// testPipelineTemplateHCL returns a minimal valid pipeline template that echoes message.
func testPipelineTemplateHCL(message string) string {
	return fmt.Sprintf(`stage "s1" {
  task "t1" {
    action "exec_command" {
      command = "echo %s"
    }
  }
}
`, message)
}

func TestPipelineTemplate(t *testing.T) {
	var id string
	orgName := "test-pipeline-template-org"
	projectName := "test-pipeline-template-project"
	name := "test-pipeline-template"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and read back a template with the defaults.
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", name, "1.0.0",
					testPipelineTemplateHCL("one"), ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "name", name),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "semantic_version", "1.0.0"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "hcl_data", testPipelineTemplateHCL("one")),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "visibility", "PROJECT"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "labels.%", "0"),
					resource.TestCheckResourceAttrPair("phobos_pipeline_template.pt", "project_id", "phobos_project.p", "id"),
					resource.TestCheckResourceAttrSet("phobos_pipeline_template.pt", "id"),
					testCaptureAttr("phobos_pipeline_template.pt", "id", &id),
				),
			},

			// Import the state by ID, then by PRN. Import downloads the content.
			{
				ResourceName:      "phobos_pipeline_template.pt",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      "phobos_pipeline_template.pt",
				ImportStateId:     "prn:pipeline_template:" + orgName + "/" + projectName + "/" + name + "/1.0.0",
				ImportState:       true,
				ImportStateVerify: true,
			},

			// Update the visibility and the labels, and switch project_id to the project's PRN:
			// the template is updated in place.
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName,
					`"prn:project:`+orgName+`/`+projectName+`"`, name, "1.0.0", testPipelineTemplateHCL("one"), `
	visibility = "ORGANIZATION"
	labels     = { team = "platform" }`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_pipeline_template.pt", "id", &id),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "visibility", "ORGANIZATION"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "labels.team", "platform"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "project_id",
						"prn:project:"+orgName+"/"+projectName),
				),
			},

			// Remove the optional attributes: they go back to their defaults, in place.
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", name, "1.0.0",
					testPipelineTemplateHCL("one"), ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged("phobos_pipeline_template.pt", "id", &id),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "visibility", "PROJECT"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "labels.%", "0"),
				),
			},

			// A content change with the same version is refused at plan.
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", name, "1.0.0",
					testPipelineTemplateHCL("two"), ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Pipeline template content changed`),
			},

			// New content with a new version replaces the template.
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", name, "1.1.0",
					testPipelineTemplateHCL("two"), ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrChanged("phobos_pipeline_template.pt", "id", &id),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "semantic_version", "1.1.0"),
					resource.TestCheckResourceAttr("phobos_pipeline_template.pt", "hcl_data", testPipelineTemplateHCL("two")),
				),
			},

			// Destroy should be covered automatically by TestCase.
		},
	})
}

// TestPipelineTemplateInvalidHCL checks invalid HCL fails at plan when it is known, and fails
// the apply before anything is created when it is only known then: Terraform validates the
// configuration again at apply, with the values known.
func TestPipelineTemplateInvalidHCL(t *testing.T) {
	orgName := "test-pipeline-template-hcl-org"
	projectName := "test-pipeline-template-hcl-project"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", "bad", "1.0.0",
					"stage \"s1\" {", ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid pipeline template`),
			},
			{
				// The project ID is unknown at plan, so the content is checked at apply.
				Config: testPipelineTemplateConfiguration(orgName, projectName, "phobos_project.p.id", "bad", "1.0.0",
					"# ${phobos_project.p.id}\nstage \"s1\" {", ""),
				ExpectError: regexp.MustCompile(`Invalid pipeline template`),
			},
		},
	})
}

// TestPipelineTemplateVersionInUse checks the documented versioning pattern. Bumping the version
// of a template an enabled schedule uses replaces it, and the default destroy-then-create fails
// on the delete and keeps the old version. One resource per version adds the new version
// without touching the old one, which is removed once nothing uses it. The test writes out one
// resource per version, as for_each expands it, because the SDK test harness cannot read
// for_each instances from the state.
func TestPipelineTemplateVersionInUse(t *testing.T) {
	orgName := "test-pipeline-template-in-use-org"
	projectName := "test-pipeline-template-in-use-project"
	const oldAddr, newAddr = "phobos_pipeline_template.v1_0_0", "phobos_pipeline_template.v1_0_1"
	var id, newID string
	version := func(resourceName, semver string) string {
		return fmt.Sprintf(`
resource "phobos_pipeline_template" "%s" {
	project_id       = phobos_project.p.id
	name             = "test-pipeline-template-in-use"
	semantic_version = "%s"
	hcl_data         = local.hcl
}`, resourceName, semver)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// One template version, used by an enabled schedule.
			{
				Config: testPipelineTemplateInUseConfiguration(orgName, projectName,
					version("v1_0_0", "1.0.0"), oldAddr+".id"),
				Check: testCaptureAttr(oldAddr, "id", &id),
			},

			// Bumping the version in place replaces the template: the old version is deleted
			// first, which Phobos refuses while the schedule uses it.
			{
				Config: testPipelineTemplateInUseConfiguration(orgName, projectName,
					version("v1_0_0", "1.0.1"), oldAddr+".id"),
				ExpectError: regexp.MustCompile(`Error deleting pipeline template(.|\n)*referenced by 1\s+enabled pipeline schedule`),
			},

			// The old version is still there, unchanged, and the new version is added as its
			// own resource beside it.
			{
				Config: testPipelineTemplateInUseConfiguration(orgName, projectName,
					version("v1_0_0", "1.0.0")+version("v1_0_1", "1.0.1"), oldAddr+".id"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testCheckAttrUnchanged(oldAddr, "id", &id),
					resource.TestCheckResourceAttr(oldAddr, "semantic_version", "1.0.0"),
					resource.TestCheckResourceAttr(newAddr, "semantic_version", "1.0.1"),
					testCaptureAttr(newAddr, "id", &newID),
				),
			},

			// Move the schedule to the new version, then remove the old version, which nothing
			// uses any more.
			{
				Config: testPipelineTemplateInUseConfiguration(orgName, projectName,
					version("v1_0_0", "1.0.0")+version("v1_0_1", "1.0.1"), newAddr+".id"),
				Check: resource.TestCheckResourceAttrPair("phobos_pipeline_schedule.ps", "pipeline_template_id",
					newAddr, "id"),
			},
			{
				Config: testPipelineTemplateInUseConfiguration(orgName, projectName,
					version("v1_0_1", "1.0.1"), newAddr+".id"),
				Check: testCheckAttrUnchanged(newAddr, "id", &newID),
			},
		},
	})
}

// testPipelineTemplateInUseConfiguration returns a project, the given template blocks and an
// enabled schedule that uses templateID.
func testPipelineTemplateInUseConfiguration(orgName, projectName, templates, templateID string) string {
	return fmt.Sprintf(`
%s

locals {
	hcl = %q
}

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}
%s

resource "phobos_pipeline_schedule" "ps" {
	project_id           = phobos_project.p.id
	name                 = "test-pipeline-template-in-use-schedule"
	pipeline_template_id = %s
	pipeline_type        = "RUNBOOK"
	cron_expression      = "0 0 1 1 *"
}
`, createOrganization(orgName, "a test organization"), testPipelineTemplateHCL("hi"), projectName, templates,
		templateID)
}

func testPipelineTemplateConfiguration(orgName, projectName, projectID, name, semver, hclData, extra string) string {
	return fmt.Sprintf(`
%s

resource "phobos_project" "p" {
	name            = "%s"
	organization_id = phobos_organization.org.id
}

resource "phobos_pipeline_template" "pt" {
	project_id       = %s
	name             = "%s"
	semantic_version = "%s"
	hcl_data         = %q
	%s
}
`, createOrganization(orgName, "a test organization"), projectName, projectID, name, semver,
		hclData, extra)
}

// TestPipelineTemplateValidateConfig checks the plan-time rules: name, strict semantic
// version, visibility and decodable HCL. A value unknown until apply is not checked.
func TestPipelineTemplateValidateConfig(t *testing.T) {
	ctx := context.Background()
	r := &pipelineTemplateResource{}
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	null := tftypes.NewValue(tftypes.String, nil)
	valid := str(testPipelineTemplateHCL("x"))

	for _, tc := range []struct {
		name                         string
		tname, semver, vis, hclValue tftypes.Value
		wantError                    bool
	}{
		{"valid", str("t1"), str("1.0.0"), null, valid, false},
		{"valid with visibility", str("t1"), str("1.0.0-rc.1"), str("GLOBAL"), valid, false},
		{"short version", str("t1"), str("1.0"), null, valid, true},
		{"version with v", str("t1"), str("v1.0.0"), null, valid, true},
		{"invalid visibility left to the visibility validator", str("t1"), str("1.0.0"), str("project"), valid, false},
		{"unclosed block", str("t1"), str("1.0.0"), null, str(`stage "s1" {`), true},
		{"no stage", str("t1"), str("1.0.0"), null, str(""), true},
		{"unknown attribute", str("t1"), str("1.0.0"), null, str("foo = 1\n"), true},
		{"variable without value", str("t1"), str("1.0.0"), null,
			str(testPipelineTemplateHCL("${var.x}") + "variable \"x\" {}\n"), false},
		{"all unknown", unknown, unknown, unknown, unknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]tftypes.Value{}
			for name, at := range objType.AttributeTypes {
				vals[name] = tftypes.NewValue(at, nil)
			}
			vals["project_id"] = str("prn:project:o/p")
			vals["name"] = tc.tname
			vals["semantic_version"] = tc.semver
			vals["visibility"] = tc.vis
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

// TestIsContentChangeWithoutNewVersion checks a content change is refused only when the name
// and semantic version stay the same.
func TestIsContentChangeWithoutNewVersion(t *testing.T) {
	m := func(name, semver string, data types.String) PipelineTemplateModel {
		return PipelineTemplateModel{Name: types.StringValue(name), SemanticVersion: types.StringValue(semver), HCLData: data}
	}
	a, b := types.StringValue("a"), types.StringValue("b")
	for _, tc := range []struct {
		name        string
		state, plan PipelineTemplateModel
		want        bool
	}{
		{"same content", m("t", "1.0.0", a), m("t", "1.0.0", a), false},
		{"content changed, same version", m("t", "1.0.0", a), m("t", "1.0.0", b), true},
		{"content and version changed", m("t", "1.0.0", a), m("t", "1.1.0", b), false},
		{"content and name changed", m("t", "1.0.0", a), m("u", "1.0.0", b), false},
		{"content unknown", m("t", "1.0.0", a), m("t", "1.0.0", types.StringUnknown()), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isContentChangeWithoutNewVersion(tc.state, tc.plan); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSendInChunks checks the content is split into chunks of at most uploadChunkSize, in order.
func TestSendInChunks(t *testing.T) {
	for _, size := range []int{0, 1, uploadChunkSize, uploadChunkSize + 1, 2*uploadChunkSize + 5} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i)
		}
		var got []byte
		var chunks int
		if err := sendInChunks(data, func(chunk []byte) error {
			if len(chunk) == 0 || len(chunk) > uploadChunkSize {
				t.Fatalf("size %d: chunk of %d bytes", size, len(chunk))
			}
			chunks++
			got = append(got, chunk...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if string(got) != string(data) {
			t.Fatalf("size %d: content differs", size)
		}
		if want := (size + uploadChunkSize - 1) / uploadChunkSize; chunks != want {
			t.Fatalf("size %d: %d chunks, want %d", size, chunks, want)
		}
	}
}
