package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/prnutil"
)

// phobosNameRegex is the rule Phobos applies to object names and variable keys: lowercase
// letters, digits, "-" and "_" (not leading or trailing), at most 64 characters.
var phobosNameRegex = config.NameRegex

// phobosNameRegexMessage is the error of a name validator, after the attribute path.
const phobosNameRegexMessage = "must contain only lowercase letters, digits, - and _, be at most 64 " +
	"characters, and start and end with a letter or a digit"

// phobosMaxDescriptionLength is the longest description Phobos accepts
// (phobos-api internal/models/models.go).
const phobosMaxDescriptionLength = 100

// validateScope checks the scope of an object that takes an optional organization_id and
// project_id: at most one of them, and at least one when requireOne is set (the object has no
// global scope). A value unknown until apply is not checked.
func validateScope(organizationID, projectID types.String, requireOne bool, diags *diag.Diagnostics) {
	if organizationID.IsUnknown() || projectID.IsUnknown() {
		return
	}
	switch {
	case !organizationID.IsNull() && !projectID.IsNull():
		diags.AddAttributeError(path.Root("project_id"), "Conflicting scope",
			"Only one of organization_id and project_id may be set.")
	case requireOne && organizationID.IsNull() && projectID.IsNull():
		diags.AddAttributeError(path.Root("organization_id"), "Missing scope",
			"One of organization_id and project_id must be set.")
	}
}

// serviceAccountScopeProblem returns why Phobos would refuse the service account in an object
// of the given scope, or "" when it cannot tell or sees no problem. It only judges a PRN,
// prn:service_account:[<org>[/<project>]/]<name>. scope is the object's scope path: none for a
// global object, [<org>] for an organization and [<org>, <project>] for a project. object names
// the object in the message. A global object takes only a global service account; an
// organization object one of its organization; a project object one of its organization or of
// the project itself.
func serviceAccountScopeProblem(serviceAccountRef string, scope []string, object string) string {
	if !prnutil.IsPRN(serviceAccountRef) {
		return ""
	}
	serviceAccount, err := prnutil.TypeServiceAccount.Parse(serviceAccountRef)
	if err != nil {
		return ""
	}
	parts := serviceAccount.PathParts()
	saScope := parts[:len(parts)-1]

	switch {
	case len(scope) == 0:
		if len(saScope) != 0 {
			return fmt.Sprintf("%s takes only a global service account, and %s is not one.", object, serviceAccountRef)
		}
	case len(saScope) == 0:
		return fmt.Sprintf("%s is a global service account, which %s cannot take.", serviceAccountRef, object)
	case saScope[0] != scope[0]:
		return fmt.Sprintf("%s belongs to organization %q, but %s belongs to organization %q.",
			serviceAccountRef, saScope[0], object, scope[0])
	case len(saScope) == 2 && len(scope) == 1:
		return fmt.Sprintf("%s is a project service account, which %s cannot take.", serviceAccountRef, object)
	case len(saScope) == 2 && saScope[1] != scope[1]:
		return fmt.Sprintf("%s belongs to project %q, but %s belongs to project %q.",
			serviceAccountRef, saScope[1], object, scope[1])
	}
	return ""
}
