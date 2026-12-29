package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// testAttributeValidators runs the validators of the attribute at names (an attribute, or an
// attribute of a nested object) of r's schema on v, and returns their diagnostics.
func testAttributeValidators(t *testing.T, r fwresource.Resource, v attr.Value, names ...string) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)

	attributes := sresp.Schema.Attributes
	var a schema.Attribute
	for i, name := range names {
		a = attributes[name]
		if a == nil {
			t.Fatalf("no attribute %s", strings.Join(names[:i+1], "."))
		}
		if i == len(names)-1 {
			break
		}
		switch n := a.(type) {
		case schema.ListNestedAttribute:
			attributes = n.NestedObject.Attributes
		case schema.SetNestedAttribute:
			attributes = n.NestedObject.Attributes
		default:
			t.Fatalf("%s is not a nested attribute", name)
		}
	}

	p := path.Root(names[len(names)-1])
	var diags diag.Diagnostics
	switch a := a.(type) {
	case schema.StringAttribute:
		for _, sv := range a.Validators {
			resp := &validator.StringResponse{}
			sv.ValidateString(ctx, validator.StringRequest{Path: p, ConfigValue: v.(types.String)}, resp)
			diags.Append(resp.Diagnostics...)
		}
	case schema.MapAttribute:
		for _, mv := range a.Validators {
			resp := &validator.MapResponse{}
			mv.ValidateMap(ctx, validator.MapRequest{Path: p, ConfigValue: v.(types.Map)}, resp)
			diags.Append(resp.Diagnostics...)
		}
	default:
		t.Fatalf("%s has no validators this helper can run", strings.Join(names, "."))
	}
	return diags
}

// testValidateConfig runs r's ValidateConfig on a configuration holding model, and returns its
// diagnostics.
func testValidateConfig(t *testing.T, r fwresource.ResourceWithValidateConfig, model any) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	var sresp fwresource.SchemaResponse
	r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
	state := tfsdk.State{Schema: sresp.Schema}
	if diags := state.Set(ctx, model); diags.HasError() {
		t.Fatalf("building the configuration: %v", diags)
	}
	resp := &fwresource.ValidateConfigResponse{}
	r.ValidateConfig(ctx, fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: state.Raw}}, resp)
	return resp.Diagnostics
}

// testErrorPaths returns the attribute paths of the errors in diags, joined with ",".
func testErrorPaths(diags diag.Diagnostics) string {
	var paths []string
	for _, d := range diags.Errors() {
		if dp, ok := d.(diag.DiagnosticWithPath); ok {
			paths = append(paths, dp.Path().String())
		} else {
			paths = append(paths, "<no path>")
		}
	}
	return strings.Join(paths, ",")
}

// TestAttributeValidators checks the attribute validators: names and descriptions, enums and
// labels. A value unknown until apply, or null, is not checked.
func TestAttributeValidators(t *testing.T) {
	str := types.StringValue
	labels := func(kv ...string) types.Map {
		m := map[string]attr.Value{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = str(kv[i+1])
		}
		return types.MapValueMust(types.StringType, m)
	}
	tooManyLabels := map[string]attr.Value{}
	for _, k := range strings.Split("a b c d e f g h i j k", " ") {
		tooManyLabels[k] = str("v")
	}

	// Every resource with a name, a description, a variable key or an environment name takes
	// the Phobos name and description rules.
	nameAttributes := []struct {
		r    fwresource.Resource
		attr string
	}{
		{&organizationResource{}, "name"},
		{&projectResource{}, "name"},
		{&environmentResource{}, "name"},
		{&agentResource{}, "name"},
		{&serviceAccountResource{}, "name"},
		{&approvalRuleResource{}, "name"},
		{&pipelineScheduleResource{}, "name"},
		{&vcsProviderResource{}, "name"},
		{&pluginResource{}, "name"},
		{&pipelineTemplateResource{}, "name"},
		{&releaseLifecycleResource{}, "name"},
		{&environmentRuleResource{}, "environment_name"},
		{&projectVariableResource{}, "key"},
	}
	for _, na := range nameAttributes {
		for _, tc := range []struct {
			name    string
			value   types.String
			wantErr bool
		}{
			{"lowercase", str("my-name_1"), false},
			{"one character", str("a"), false},
			{"64 characters", str(strings.Repeat("a", 64)), false},
			{"65 characters", str(strings.Repeat("a", 65)), true},
			{"empty", str(""), true},
			{"uppercase", str("Bad_Name"), true},
			{"space", str("bad name"), true},
			{"leading dash", str("-bad"), true},
			{"trailing underscore", str("bad_"), true},
			{"null", types.StringNull(), false},
			{"unknown", types.StringUnknown(), false},
		} {
			t.Run(na.attr+"/"+tc.name, func(t *testing.T) {
				diags := testAttributeValidators(t, na.r, tc.value, na.attr)
				if diags.HasError() != tc.wantErr {
					t.Fatalf("%T %s = %v: HasError = %v, want %v: %v", na.r, na.attr, tc.value, diags.HasError(), tc.wantErr, diags)
				}
			})
		}
	}

	descriptionResources := []fwresource.Resource{
		&organizationResource{}, &projectResource{}, &environmentResource{}, &agentResource{},
		&serviceAccountResource{}, &approvalRuleResource{}, &pipelineScheduleResource{}, &vcsProviderResource{},
	}
	for _, r := range descriptionResources {
		for _, tc := range []struct {
			name    string
			value   types.String
			wantErr bool
		}{
			{"empty", str(""), false},
			{"100 characters", str(strings.Repeat("d", phobosMaxDescriptionLength)), false},
			{"101 characters", str(strings.Repeat("d", phobosMaxDescriptionLength+1)), true},
			{"null", types.StringNull(), false},
			{"unknown", types.StringUnknown(), false},
		} {
			t.Run("description/"+tc.name, func(t *testing.T) {
				if diags := testAttributeValidators(t, r, tc.value, "description"); diags.HasError() != tc.wantErr {
					t.Fatalf("%T description: HasError = %v, want %v: %v", r, diags.HasError(), tc.wantErr, diags)
				}
			})
		}
	}

	for _, tc := range []struct {
		name    string
		r       fwresource.Resource
		attr    []string
		value   attr.Value
		wantErr bool
	}{
		{"vcs type GITLAB", &vcsProviderResource{}, []string{"type"}, str("GITLAB"), false},
		{"vcs type GITHUB", &vcsProviderResource{}, []string{"type"}, str("GITHUB"), false},
		{"vcs type lowercase", &vcsProviderResource{}, []string{"type"}, str("gitlab"), true},
		{"vcs auth type ACCESS_TOKEN", &vcsProviderResource{}, []string{"auth_type"}, str("ACCESS_TOKEN"), false},
		{"vcs auth type OAUTH", &vcsProviderResource{}, []string{"auth_type"}, str("OAUTH"), false},
		{"vcs auth type invalid", &vcsProviderResource{}, []string{"auth_type"}, str("BASIC"), true},
		{"variable pipeline type DEPLOYMENT", &projectVariableResource{}, []string{"pipeline_type"}, str("DEPLOYMENT"), false},
		{"variable pipeline type RUNBOOK", &projectVariableResource{}, []string{"pipeline_type"}, str("RUNBOOK"), false},
		{"variable pipeline type NESTED", &projectVariableResource{}, []string{"pipeline_type"}, str("NESTED"), true},
		{"schedule pipeline type RUNBOOK", &pipelineScheduleResource{}, []string{"pipeline_type"}, str("RUNBOOK"), false},
		{"schedule pipeline type invalid", &pipelineScheduleResource{}, []string{"pipeline_type"}, str("RELEASE_LIFECYCLE"), true},
		{"schedule variable category HCL", &pipelineScheduleResource{}, []string{"variables", "category"}, str("HCL"), false},
		{"schedule variable category invalid", &pipelineScheduleResource{}, []string{"variables", "category"}, str("TERRAFORM"), true},
		{"visibility PROJECT", &pipelineTemplateResource{}, []string{"visibility"}, str("PROJECT"), false},
		{"visibility GLOBAL", &pipelineTemplateResource{}, []string{"visibility"}, str("GLOBAL"), false},
		{"visibility invalid", &pipelineTemplateResource{}, []string{"visibility"}, str("PUBLIC"), true},
		{"bound claims type GLOB", &serviceAccountResource{}, []string{"oidc_trust_policies", "bound_claims_type"}, str("GLOB"), false},
		{"bound claims type invalid", &serviceAccountResource{}, []string{"oidc_trust_policies", "bound_claims_type"}, str("REGEX"), true},
		{"enum unknown", &vcsProviderResource{}, []string{"type"}, types.StringUnknown(), false},
		{"labels valid", &pipelineTemplateResource{}, []string{"labels"}, labels("team", "Platform Team", "tier", "a-1_b"), false},
		{"labels empty", &pipelineTemplateResource{}, []string{"labels"}, labels(), false},
		{"labels too many", &pipelineTemplateResource{}, []string{"labels"}, types.MapValueMust(types.StringType, tooManyLabels), true},
		{"label key uppercase", &pipelineTemplateResource{}, []string{"labels"}, labels("Team", "x"), true},
		{"label value empty", &pipelineTemplateResource{}, []string{"labels"}, labels("team", ""), true},
		{"label value with a dot", &pipelineTemplateResource{}, []string{"labels"}, labels("team", "a.b"), true},
		{"label value 256 characters", &pipelineTemplateResource{}, []string{"labels"}, labels("team", strings.Repeat("v", 256)), true},
		{"labels unknown", &pipelineTemplateResource{}, []string{"labels"}, types.MapUnknown(types.StringType), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diags := testAttributeValidators(t, tc.r, tc.value, tc.attr...); diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
		})
	}
}

func TestValidateScope(t *testing.T) {
	str := types.StringValue
	null, unknown := types.StringNull(), types.StringUnknown()
	for _, tc := range []struct {
		name         string
		org, project types.String
		requireOne   bool
		wantAttr     string // "" for no error
	}{
		{"organization", str("o"), null, true, ""},
		{"project", null, str("p"), true, ""},
		{"both", str("o"), str("p"), false, "project_id"},
		{"neither, global allowed", null, null, false, ""},
		{"neither, scope required", null, null, true, "organization_id"},
		{"organization unknown", unknown, str("p"), true, ""},
		{"project unknown", null, unknown, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Diagnostics
			validateScope(tc.org, tc.project, tc.requireOne, &diags)
			if tc.wantAttr == "" {
				if diags.HasError() {
					t.Fatalf("unexpected error: %v", diags)
				}
				return
			}
			if diags.ErrorsCount() != 1 {
				t.Fatalf("want one error on %s, got %v", tc.wantAttr, diags)
			}
			d, ok := diags.Errors()[0].(diag.DiagnosticWithPath)
			if !ok || !d.Path().Equal(path.Root(tc.wantAttr)) {
				t.Fatalf("want error on %s, got %v", tc.wantAttr, diags)
			}
		})
	}
}

func TestServiceAccountScopeProblem(t *testing.T) {
	for _, tc := range []struct {
		name, serviceAccount string
		scope                []string
		want                 string
	}{
		{"global object, global service account", "prn:service_account:sa", nil, ""},
		{"global object, organization service account", "prn:service_account:o/sa", nil, "takes only a global service account"},
		{"organization, its service account", "prn:service_account:o/sa", []string{"o"}, ""},
		{"organization, global service account", "prn:service_account:sa", []string{"o"}, "global service account"},
		{"organization, other organization", "prn:service_account:x/sa", []string{"o"}, `belongs to organization "x"`},
		{"organization, project service account", "prn:service_account:o/p/sa", []string{"o"}, "project service account"},
		{"project, organization service account", "prn:service_account:o/sa", []string{"o", "p"}, ""},
		{"project, its service account", "prn:service_account:o/p/sa", []string{"o", "p"}, ""},
		{"project, other project", "prn:service_account:o/q/sa", []string{"o", "p"}, `belongs to project "q"`},
		{"project, other organization", "prn:service_account:x/sa", []string{"o", "p"}, `belongs to organization "x"`},
		{"project, global service account", "prn:service_account:sa", []string{"o", "p"}, "global service account"},
		{"service account GID", "U0VSVklDRQ", []string{"o"}, ""},
		{"wrong PRN type", "prn:team:sa", []string{"o"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := serviceAccountScopeProblem(tc.serviceAccount, tc.scope, "the object")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("serviceAccountScopeProblem(%q, %v) = %q, want one containing %q",
					tc.serviceAccount, tc.scope, got, tc.want)
			}
		})
	}
}
