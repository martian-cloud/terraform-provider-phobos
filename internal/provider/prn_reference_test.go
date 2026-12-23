package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	sdkresource "github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
)

const (
	unitOrgGID   = "UNITORGGIDAAAAAAAAAAAAAAAAAAAAAA"
	unitOrgPRN   = "prn:organization:some-org"
	unitOtherGID = "UNITOTHERGIDAAAAAAAAAAAAAAAAAAAA"
)

func TestKeepOrRefresh(t *testing.T) {
	cases := []struct {
		name   string
		stored types.String
		apiPRN string
		want   string
	}{
		{"null takes the API Global ID", types.StringNull(), unitOrgPRN, unitOrgGID},
		{"same Global ID is kept", types.StringValue(unitOrgGID), unitOrgPRN, unitOrgGID},
		{"same PRN is kept", types.StringValue(unitOrgPRN), unitOrgPRN, unitOrgPRN},
		{"different Global ID is drift", types.StringValue(unitOtherGID), unitOrgPRN, unitOrgGID},
		{"different PRN is drift", types.StringValue("prn:organization:other"), unitOrgPRN, unitOrgGID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepOrRefresh(tc.stored, unitOrgGID, tc.apiPRN).ValueString(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Without a reachable API, a PRN cannot be resolved; the stored value must be kept rather
// than reported as drift.
func TestKeepOrRefreshResolveWithoutAPI(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		stored types.String
		want   string
	}{
		{"null takes the API Global ID", types.StringNull(), unitOrgGID},
		{"same Global ID is kept", types.StringValue(unitOrgGID), unitOrgGID},
		{"different Global ID is drift", types.StringValue(unitOtherGID), unitOrgGID},
		{"unresolvable PRN is kept", types.StringValue(unitOrgPRN), unitOrgPRN},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := keepOrRefreshResolve(ctx, nil, tc.stored, unitOrgGID, prnutil.TypeOrganization).ValueString()
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveObjectGIDRejectsWithoutLookup(t *testing.T) {
	ctx := context.Background()
	if _, err := resolveObjectGID(ctx, nil, unitOrgGID, prnutil.TypeOrganization); err == nil {
		t.Fatal("nil client: expected an error")
	}
	// A configured client with no sub-clients: these must fail before any API call.
	c := &client.Client{}
	if _, err := resolveObjectGID(ctx, c, "prn:project:some-org/p", prnutil.TypeOrganization); err == nil {
		t.Fatal("PRN of another type: expected an error")
	}
	if _, err := resolveObjectGID(ctx, c, unitOrgGID, prnutil.TypeComment); err == nil {
		t.Fatal("unsupported type: expected an error")
	}
}

// With no client, requireReplaceIfDifferentObject cannot prove two different strings name
// the same object, so it must behave like a plain RequiresReplace.
func TestRequireReplaceIfDifferentObjectWithoutAPI(t *testing.T) {
	ctx := context.Background()
	s := schema.Schema{Attributes: map[string]schema.Attribute{"organization_id": schema.StringAttribute{Optional: true}}}
	objType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"organization_id": tftypes.String}}
	obj := func(v tftypes.Value) tftypes.Value {
		return tftypes.NewValue(objType, map[string]tftypes.Value{"organization_id": v})
	}
	str := func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	null := tftypes.NewValue(objType, nil)

	cases := []struct {
		name        string
		prior, plan tftypes.Value
		wantReplace bool
		wantWarning bool
	}{
		{"create", null, obj(str(unitOrgGID)), false, false},
		{"destroy", obj(str(unitOrgGID)), null, false, false},
		{"unchanged", obj(str(unitOrgGID)), obj(str(unitOrgGID)), false, false},
		{"changed, cannot resolve", obj(str(unitOrgGID)), obj(str(unitOrgPRN)), true, true},
		{"two different Global IDs", obj(str(unitOrgGID)), obj(str(unitOrgGID + "x")), true, false},
		{"planned unknown", obj(str(unitOrgGID)), obj(tftypes.NewValue(tftypes.String, tftypes.UnknownValue)), true, false},
		{"null to a value", obj(tftypes.NewValue(tftypes.String, nil)), obj(str(unitOrgGID)), true, false},
		{"a value to null", obj(str(unitOrgGID)), obj(tftypes.NewValue(tftypes.String, nil)), true, false},
		{"null unchanged", obj(tftypes.NewValue(tftypes.String, nil)), obj(tftypes.NewValue(tftypes.String, nil)), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := resource.ModifyPlanRequest{
				State: tfsdk.State{Schema: s, Raw: tc.prior},
				Plan:  tfsdk.Plan{Schema: s, Raw: tc.plan},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			requireReplaceIfDifferentObject(ctx, nil, req, resp, path.Root("organization_id"), prnutil.TypeOrganization)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if got := len(resp.RequiresReplace) > 0; got != tc.wantReplace {
				t.Fatalf("RequiresReplace = %v, want %v", got, tc.wantReplace)
			}
			if got := resp.Diagnostics.WarningsCount() > 0; got != tc.wantWarning {
				t.Fatalf("warning = %v, want %v", got, tc.wantWarning)
			}
		})
	}
}

func TestKeepPlanned(t *testing.T) {
	cases := []struct {
		name    string
		planned types.String
		apiGID  string
		want    types.String
	}{
		{"known PRN is kept", types.StringValue(unitOrgPRN), unitOrgGID, types.StringValue(unitOrgPRN)},
		{"known GID is kept", types.StringValue(unitOrgGID), unitOtherGID, types.StringValue(unitOrgGID)},
		{"unknown takes the API ID", types.StringUnknown(), unitOrgGID, types.StringValue(unitOrgGID)},
		{"null takes the API ID", types.StringNull(), unitOrgGID, types.StringValue(unitOrgGID)},
		{"no reference stays null", types.StringNull(), "", types.StringNull()},
		{"unknown with no reference is null", types.StringUnknown(), "", types.StringNull()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepPlanned(tc.planned, tc.apiGID); !got.Equal(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// testCaptureAttr records an attribute's value from state into dst.
func testCaptureAttr(name, key string, dst *string) sdkresource.TestCheckFunc {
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
func testCheckAttrUnchanged(name, key string, want *string) sdkresource.TestCheckFunc {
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
func testCheckAttrChanged(name, key string, previous *string) sdkresource.TestCheckFunc {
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
