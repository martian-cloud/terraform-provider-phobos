package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"
)

// phobosNameRegex is the rule Phobos applies to object names and variable keys: lowercase
// letters, digits, "-" and "_" (not leading or trailing), at most 64 characters.
var phobosNameRegex = config.NameRegex

// phobosMaxDescriptionLength is the longest description Phobos accepts
// (phobos-api internal/models/models.go).
const phobosMaxDescriptionLength = 100

// phobosNameProblem returns why Phobos would refuse a name (verifyValidName in phobos-api
// internal/models/models.go), or "" when it accepts it. A value unknown until apply, or
// null, is not checked.
func phobosNameProblem(name types.String) string {
	if !isKnownValue(name) || phobosNameRegex.MatchString(name.ValueString()) {
		return ""
	}
	return fmt.Sprintf("%q is not a valid name: use lowercase letters, digits, - and _, up to 64 characters, "+
		"starting and ending with a letter or a digit.", name.ValueString())
}

// phobosDescriptionProblem returns why Phobos would refuse a description
// (verifyValidDescription in phobos-api internal/models/models.go), or "" when it accepts it.
// A value unknown until apply, or null, is not checked.
func phobosDescriptionProblem(description types.String) string {
	if !isKnownValue(description) || len(description.ValueString()) <= phobosMaxDescriptionLength {
		return ""
	}
	return fmt.Sprintf("The description cannot be longer than %d characters.", phobosMaxDescriptionLength)
}

// validatePhobosName rejects at plan time a name Phobos would refuse. A value unknown until
// apply is not checked.
func validatePhobosName(name types.String, p path.Path, diags *diag.Diagnostics) {
	if problem := phobosNameProblem(name); problem != "" {
		diags.AddAttributeError(p, "Invalid name", problem)
	}
}

// validatePhobosDescription rejects at plan time a description Phobos would refuse. A value
// unknown until apply is not checked.
func validatePhobosDescription(description types.String, p path.Path, diags *diag.Diagnostics) {
	if problem := phobosDescriptionProblem(description); problem != "" {
		diags.AddAttributeError(p, "Invalid description", problem)
	}
}

// validateNameAndDescription checks the "name" and "description" attributes of a resource
// configuration. Every resource that has both calls it from ValidateConfig, so a rename that
// forces a replacement cannot delete the old object before the create fails.
func validateNameAndDescription(ctx context.Context, cfg tfsdk.Config, diags *diag.Diagnostics) {
	var name, description types.String
	var d diag.Diagnostics
	d.Append(cfg.GetAttribute(ctx, path.Root("name"), &name)...)
	d.Append(cfg.GetAttribute(ctx, path.Root("description"), &description)...)
	diags.Append(d...)
	if d.HasError() {
		return
	}
	validatePhobosName(name, path.Root("name"), diags)
	validatePhobosDescription(description, path.Root("description"), diags)
}
