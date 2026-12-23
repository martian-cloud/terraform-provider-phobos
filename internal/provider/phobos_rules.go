package provider

import "gitlab.com/infor-cloud/martian-cloud/phobos/phobos-api/pkg/hcl/config"

// phobosNameRegex is the rule Phobos applies to object names and variable keys: lowercase
// letters, digits, "-" and "_" (not leading or trailing), at most 64 characters.
var phobosNameRegex = config.NameRegex

// phobosMaxDescriptionLength is the longest description Phobos accepts
// (phobos-api internal/models/models.go).
const phobosMaxDescriptionLength = 100
