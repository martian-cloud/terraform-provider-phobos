package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/client"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
	pb "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/protos/gen"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Reference attributes (organization_id, project_id, ...) accept either a Global ID or a PRN.
// State keeps whichever form the configuration uses: the helpers below only replace it
// with the API's Global ID when it names a different object (drift), and only force a
// replacement when the old and new values name different objects.

// sameReference reports whether a stored reference value (a PRN or a Global ID)
// still points to the same object as the authoritative value returned by the API.
//
//   - stored: the value currently in state (what the caller wrote: a PRN or a GID).
//   - apiGID: the object's Global ID from the API response.
//   - apiPRN: the object's PRN from the API response (its own Metadata.Prn, or the
//     parent path built into an organization or project PRN). May be empty if not available.
//
// A stored Global ID matches when it equals apiGID. A stored PRN matches when it
// equals apiPRN. Anything else means the reference now points elsewhere (drift).
func sameReference(stored types.String, apiGID, apiPRN string) bool {
	if stored.IsNull() || stored.IsUnknown() {
		return false
	}
	v := stored.ValueString()
	if prnutil.IsPRN(v) {
		return apiPRN != "" && v == apiPRN
	}
	return v == apiGID
}

// keepOrRefresh returns the value to store for a reference attribute after reading the
// object back, when the API response lets the referenced object's PRN be built. If the
// stored value still names the same object it is preserved, so a PRN the caller wrote is
// not rewritten to a Global ID. Otherwise the API's Global ID is taken, so a change made
// outside Terraform shows up as drift. Use keepOrRefreshResolve when no PRN is available.
func keepOrRefresh(stored types.String, apiGID, apiPRN string) types.String {
	if sameReference(stored, apiGID, apiPRN) {
		return stored
	}
	return types.StringValue(apiGID)
}

// keepOrRefreshResolve is keepOrRefresh for a response that carries only the referenced
// object's Global ID. A stored PRN is resolved to its Global ID to compare. If the PRN no
// longer names any object, the API's Global ID is taken (drift); on any other lookup
// error the stored value is kept rather than reporting drift that may not exist.
func keepOrRefreshResolve(ctx context.Context, c *client.Client, stored types.String,
	apiGID string, t prnutil.Type,
) types.String {
	if stored.IsNull() || stored.IsUnknown() {
		return types.StringValue(apiGID)
	}
	v := stored.ValueString()
	if !prnutil.IsPRN(v) {
		return keepOrRefresh(stored, apiGID, "")
	}
	gid, err := resolveObjectGID(ctx, c, v, t)
	switch {
	case err == nil && gid == apiGID:
		return stored
	case err == nil, status.Code(err) == codes.NotFound:
		return types.StringValue(apiGID)
	default:
		return stored
	}
}

// resolveObjectGID resolves a reference value (a PRN or a Global ID) to the Global ID of
// the object it names, which must be of type t. The Get*ByID call for t is used; all of
// them accept either form. A PRN of a different type is an error.
func resolveObjectGID(ctx context.Context, c *client.Client, ref string, t prnutil.Type) (string, error) {
	if c == nil {
		return "", fmt.Errorf("provider is not configured")
	}
	if prnutil.IsPRN(ref) {
		parsed, err := prnutil.ParseAny(ref)
		if err != nil {
			return "", err
		}
		if parsed.Type() != t {
			return "", fmt.Errorf("%q is a %s PRN, expected a %s", ref, parsed.Type(), t)
		}
	}
	get, ok := objectGIDGetters[t]
	if !ok {
		return "", fmt.Errorf("resolving a %s reference is not supported", t)
	}
	return get(ctx, c, ref)
}

// objectGIDGetters returns the Global ID of the object a reference names, one entry per
// type a reference attribute can point to.
var objectGIDGetters = map[prnutil.Type]func(ctx context.Context, c *client.Client, ref string) (string, error){
	prnutil.TypeOrganization: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		o, err := c.OrganizationsClient.GetOrganizationByID(ctx, &pb.GetOrganizationByIdRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return o.Metadata.Id, nil
	},
	prnutil.TypeProject: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		p, err := c.ProjectsClient.GetProjectByID(ctx, &pb.GetProjectByIdRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return p.Metadata.Id, nil
	},
	prnutil.TypeAgent: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		a, err := c.AgentsClient.GetAgentByID(ctx, &pb.GetAgentByIDRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return a.Metadata.Id, nil
	},
	prnutil.TypeServiceAccount: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		sa, err := c.ServiceAccountsClient.GetServiceAccountByID(ctx, &pb.GetServiceAccountByIDRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return sa.Metadata.Id, nil
	},
	prnutil.TypeTeam: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		t, err := c.TeamsClient.GetTeamByID(ctx, &pb.GetTeamByIdRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return t.Metadata.Id, nil
	},
	prnutil.TypeUser: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		u, err := c.UsersClient.GetUserByID(ctx, &pb.GetUserByIDRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return u.Metadata.Id, nil
	},
	prnutil.TypePipelineTemplate: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		pt, err := c.PipelineTemplatesClient.GetPipelineTemplateByID(ctx, &pb.GetPipelineTemplateByIdRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return pt.Metadata.Id, nil
	},
	prnutil.TypeReleaseLifecycle: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		rl, err := c.ReleaseLifecyclesClient.GetReleaseLifecycleByID(ctx, &pb.GetReleaseLifecycleByIdRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return rl.Metadata.Id, nil
	},
	prnutil.TypeRole: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		r, err := c.RolesClient.GetRoleByID(ctx, &pb.GetRoleByIDRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return r.Metadata.Id, nil
	},
	prnutil.TypeEnvironment: func(ctx context.Context, c *client.Client, ref string) (string, error) {
		e, err := c.EnvironmentsClient.GetEnvironmentByID(ctx, &pb.GetEnvironmentByIDRequest{Id: ref})
		if err != nil {
			return "", err
		}
		return e.Metadata.Id, nil
	},
}

// referenceGID returns the Global ID a reference names. A Global ID is already the
// object's one canonical ID and is returned as is; only a PRN is looked up.
func referenceGID(ctx context.Context, c *client.Client, ref string, t prnutil.Type) (string, error) {
	if !prnutil.IsPRN(ref) {
		return ref, nil
	}
	return resolveObjectGID(ctx, c, ref, t)
}

// sameObject reports whether two reference values (each a Global ID or a PRN) name the same
// object of type t. A reference that names no object (NotFound) is a different object, not an
// error. Any other lookup error means sameness is unknown: it returns false with that error.
func sameObject(ctx context.Context, c *client.Client, a, b string, t prnutil.Type) (bool, error) {
	if a == b {
		return true, nil
	}
	aGID, aErr := referenceGID(ctx, c, a, t)
	bGID, bErr := referenceGID(ctx, c, b, t)
	if aErr == nil && bErr == nil {
		return aGID == bGID, nil
	}
	var lookupErrs []error
	for _, e := range []error{aErr, bErr} {
		if e != nil && status.Code(e) != codes.NotFound {
			lookupErrs = append(lookupErrs, e)
		}
	}
	return false, errors.Join(lookupErrs...)
}

// requireReplaceIfDifferentObject is called from ModifyPlan for a reference attribute the
// API cannot update in place. It forces a replacement only when the prior and planned
// values name different objects of type t. Two forms of the same object (a Global ID and
// its PRN) plan an in-place update that only changes the stored form. The planned value
// itself is never modified, so the plan always matches the configuration.
//
// The check cannot be a RequiresReplaceIf plan modifier: the framework builds schemas
// from an unconfigured resource, so a schema-level closure would have no API client.
// It mirrors stringplanmodifier.RequiresReplace exactly — no replacement on create or
// destroy or for equal values, a replacement for any other difference, including to or
// from null or unknown — with one exemption: two known values that resolve to the same
// object. Whenever sameness cannot be established (no client, a failed lookup) it
// replaces, so it never replaces less than a plain RequiresReplace would.
func requireReplaceIfDifferentObject(ctx context.Context, c *client.Client,
	req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, p path.Path, t prnutil.Type,
) {
	// Nothing to compare on create, nothing to plan on destroy.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var prior, planned types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, p, &prior)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, p, &planned)...)
	if resp.Diagnostics.HasError() || planned.Equal(prior) {
		return
	}
	if isKnownValue(prior) && isKnownValue(planned) {
		same, err := sameObject(ctx, c, prior.ValueString(), planned.ValueString(), t)
		if same {
			return
		}
		if err != nil {
			resp.Diagnostics.AddAttributeWarning(p, "Could not compare reference values",
				fmt.Sprintf("Planning a replacement because %q and %q could not both be resolved, so "+
					"it is not known whether they name the same object: %s", prior.ValueString(),
					planned.ValueString(), err))
		}
	}
	resp.RequiresReplace = append(resp.RequiresReplace, p)
}

// isKnownValue reports whether v is neither null nor unknown.
func isKnownValue(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// keepPlanned returns the reference value to store after Create or Update. A known planned
// value is kept: the API acted on exactly that object, so it is correct by definition and
// no comparison is needed. Otherwise (an Optional+Computed reference set through its path
// counterpart, or left unset) the API's Global ID is taken, and an empty one means there is
// no reference, as for a global object's parent.
func keepPlanned(planned types.String, apiGID string) types.String {
	if isKnownValue(planned) {
		return planned
	}
	if apiGID == "" {
		return types.StringNull()
	}
	return types.StringValue(apiGID)
}
