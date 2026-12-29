package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"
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
