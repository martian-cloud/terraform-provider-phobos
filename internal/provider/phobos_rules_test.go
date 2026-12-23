package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestPhobosNameProblem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   types.String
		wantErr bool
	}{
		{"lowercase", types.StringValue("my-name_1"), false},
		{"one character", types.StringValue("a"), false},
		{"64 characters", types.StringValue(strings.Repeat("a", 64)), false},
		{"65 characters", types.StringValue(strings.Repeat("a", 65)), true},
		{"empty", types.StringValue(""), true},
		{"uppercase", types.StringValue("Bad_Name"), true},
		{"space", types.StringValue("bad name"), true},
		{"leading dash", types.StringValue("-bad"), true},
		{"trailing underscore", types.StringValue("bad_"), true},
		{"null", types.StringNull(), false},
		{"unknown", types.StringUnknown(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := phobosNameProblem(tc.value) != ""; got != tc.wantErr {
				t.Fatalf("problem = %v, want %v", got, tc.wantErr)
			}
		})
	}
}

func TestPhobosDescriptionProblem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   types.String
		wantErr bool
	}{
		{"empty", types.StringValue(""), false},
		{"100 characters", types.StringValue(strings.Repeat("d", phobosMaxDescriptionLength)), false},
		{"101 characters", types.StringValue(strings.Repeat("d", phobosMaxDescriptionLength+1)), true},
		{"null", types.StringNull(), false},
		{"unknown", types.StringUnknown(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := phobosDescriptionProblem(tc.value) != ""; got != tc.wantErr {
				t.Fatalf("problem = %v, want %v", got, tc.wantErr)
			}
		})
	}
}

// TestNameAndDescriptionValidateConfig checks that every resource whose rename forces a
// replacement rejects an invalid name or description at plan, and skips unknown values.
func TestNameAndDescriptionValidateConfig(t *testing.T) {
	ctx := context.Background()
	unknown := tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	str := func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

	// valid holds the attributes, other than name and description, each resource needs to
	// pass its own ValidateConfig.
	for _, rc := range []struct {
		name  string
		r     fwresource.ResourceWithValidateConfig
		valid map[string]tftypes.Value
	}{
		{"organization", &organizationResource{}, nil},
		{"project", &projectResource{}, map[string]tftypes.Value{"organization_id": str("o")}},
		{"environment", &environmentResource{}, map[string]tftypes.Value{"project_id": str("p")}},
		{"agent", &agentResource{}, map[string]tftypes.Value{"organization_id": str("o"),
			"run_untagged_jobs": tftypes.NewValue(tftypes.Bool, true)}},
		{"service_account", &serviceAccountResource{}, map[string]tftypes.Value{"organization_id": str("o")}},
	} {
		var sresp fwresource.SchemaResponse
		rc.r.Schema(ctx, fwresource.SchemaRequest{}, &sresp)
		objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)

		for _, tc := range []struct {
			name, wantAttr string
			fields         map[string]tftypes.Value
		}{
			{"valid", "", map[string]tftypes.Value{"name": str("good-name"), "description": str("fine")}},
			{"uppercase name", "name", map[string]tftypes.Value{"name": str("Bad_Name")}},
			{"name with a space", "name", map[string]tftypes.Value{"name": str("bad name")}},
			{"long description", "description", map[string]tftypes.Value{"name": str("ok"),
				"description": str(strings.Repeat("d", phobosMaxDescriptionLength+1))}},
			{"unknown values", "", map[string]tftypes.Value{"name": unknown, "description": unknown}},
		} {
			t.Run(rc.name+"/"+tc.name, func(t *testing.T) {
				vals := map[string]tftypes.Value{}
				for name, at := range objType.AttributeTypes {
					vals[name] = tftypes.NewValue(at, nil)
				}
				for k, v := range rc.valid {
					vals[k] = v
				}
				for k, v := range tc.fields {
					vals[k] = v
				}
				req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, vals)}}
				resp := &fwresource.ValidateConfigResponse{}
				rc.r.ValidateConfig(ctx, req, resp)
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
}
