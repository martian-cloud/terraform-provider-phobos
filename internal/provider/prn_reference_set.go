package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A set of references (user_ids, team_ids, ...) follows the rules of a single reference
// attribute: each element accepts a Global ID or a PRN, and state keeps the form the
// configuration used. The API returns Global IDs only.

// referenceSetValues returns the elements of a known set of strings. A null or unknown set
// gives nil.
func referenceSetValues(ctx context.Context, s types.Set) ([]string, diag.Diagnostics) {
	if s.IsNull() || s.IsUnknown() {
		return nil, nil
	}
	values := []string{}
	diags := s.ElementsAs(ctx, &values, false)
	return values, diags
}

// referenceSetFromGIDs builds the set to store from the API's Global IDs. No elements is an
// empty set, not null, to match the empty-set default of an unset attribute.
func referenceSetFromGIDs(ctx context.Context, apiGIDs []string) (types.Set, diag.Diagnostics) {
	if apiGIDs == nil {
		apiGIDs = []string{}
	}
	return types.SetValueFrom(ctx, types.StringType, apiGIDs)
}

// keepPlannedReferenceSet returns the set to store after Create or Update. A known planned
// set is kept: the API acted on exactly those objects. Otherwise the API's Global IDs are
// taken.
func keepPlannedReferenceSet(ctx context.Context, planned types.Set, apiGIDs []string) (types.Set, diag.Diagnostics) {
	if !planned.IsNull() && !planned.IsUnknown() {
		return planned, nil
	}
	return referenceSetFromGIDs(ctx, apiGIDs)
}

// keepOrRefreshResolveReferenceSet is keepOrRefreshResolve for a set of references, used in
// Read. Each stored element that still names one of the API's objects is kept in its stored
// form. A stored element that names none of them is dropped, and an API object no stored
// element names is added by its Global ID, so a change made outside Terraform shows up as
// drift. A stored PRN is resolved to compare; if a lookup fails for any reason other than
// NotFound, the stored set is kept rather than reporting drift that may not exist.
func keepOrRefreshResolveReferenceSet(ctx context.Context, c *client.Client, stored types.Set,
	apiGIDs []string, t prnutil.Type,
) (types.Set, diag.Diagnostics) {
	if stored.IsNull() || stored.IsUnknown() {
		return referenceSetFromGIDs(ctx, apiGIDs)
	}
	storedValues, diags := referenceSetValues(ctx, stored)
	if diags.HasError() {
		return stored, diags
	}

	remaining := make(map[string]bool, len(apiGIDs))
	for _, g := range apiGIDs {
		remaining[g] = true
	}

	result := []string{}
	for _, v := range storedValues {
		gid, err := referenceGID(ctx, c, v, t)
		switch {
		case err == nil && remaining[gid]:
			result = append(result, v)
			delete(remaining, gid)
		case err == nil, status.Code(err) == codes.NotFound:
			// The element names an object the API no longer lists: drift, dropped.
		default:
			return stored, nil
		}
	}

	added := make([]string, 0, len(remaining))
	for g := range remaining {
		added = append(added, g)
	}
	sort.Strings(added)
	result = append(result, added...)

	return types.SetValueFrom(ctx, types.StringType, result)
}
