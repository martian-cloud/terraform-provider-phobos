package provider

import (
	"context"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
)

func testStringSet(v ...string) types.Set {
	elems := make([]attr.Value, len(v))
	for i, s := range v {
		elems[i] = types.StringValue(s)
	}
	return types.SetValueMust(types.StringType, elems)
}

func testSetStrings(t *testing.T, s types.Set) []string {
	t.Helper()
	values, d := referenceSetValues(context.Background(), s)
	if d.HasError() {
		t.Fatalf("reading set: %v", d)
	}
	sort.Strings(values)
	return values
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestKeepOrRefreshResolveReferenceSet covers the cases that need no API lookup: Global IDs,
// and a PRN whose lookup fails (no client), which keeps the stored set.
func TestKeepOrRefreshResolveReferenceSet(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		stored  types.Set
		apiGIDs []string
		want    []string
	}{
		{"null stored takes the API", types.SetNull(types.StringType), []string{"b", "a"}, []string{"a", "b"}},
		{"unknown stored takes the API", types.SetUnknown(types.StringType), []string{"a"}, []string{"a"}},
		{"null API list is an empty set", types.SetNull(types.StringType), nil, []string{}},
		{"same GIDs kept", testStringSet("a", "b"), []string{"b", "a"}, []string{"a", "b"}},
		{"removed outside Terraform", testStringSet("a", "b"), []string{"a"}, []string{"a"}},
		{"added outside Terraform", testStringSet("a"), []string{"a", "c"}, []string{"a", "c"}},
		{"emptied outside Terraform", testStringSet("a"), nil, []string{}},
		{"PRN that cannot be resolved keeps the stored set", testStringSet("prn:user:x", "a"), []string{"b"},
			[]string{"a", "prn:user:x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, d := keepOrRefreshResolveReferenceSet(ctx, nil, tc.stored, tc.apiGIDs, prnutil.TypeUser)
			if d.HasError() {
				t.Fatalf("unexpected error: %v", d)
			}
			if got.IsNull() || got.IsUnknown() {
				t.Fatalf("got %v, want a known set", got)
			}
			if values := testSetStrings(t, got); !equalStrings(values, tc.want) {
				t.Fatalf("got %v, want %v", values, tc.want)
			}
		})
	}
}

func TestKeepPlannedReferenceSet(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		planned types.Set
		apiGIDs []string
		want    []string
	}{
		{"known plan kept", testStringSet("prn:user:x"), []string{"gid"}, []string{"prn:user:x"}},
		{"empty plan kept", testStringSet(), []string{"gid"}, []string{}},
		{"unknown plan takes the API", types.SetUnknown(types.StringType), []string{"gid"}, []string{"gid"}},
		{"null plan with no API values is empty", types.SetNull(types.StringType), nil, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, d := keepPlannedReferenceSet(ctx, tc.planned, tc.apiGIDs)
			if d.HasError() {
				t.Fatalf("unexpected error: %v", d)
			}
			if values := testSetStrings(t, got); !equalStrings(values, tc.want) {
				t.Fatalf("got %v, want %v", values, tc.want)
			}
		})
	}
}
