# A release lifecycle can be imported by its PRN, which is "prn:release_lifecycle:"
# followed by the organization name, the project name for a project release
# lifecycle, and the release lifecycle name.
import {
  to = phobos_release_lifecycle.example
  id = "prn:release_lifecycle:my-org/standard"
}

# The release lifecycle's ID also works as the id, shown by the "id" attribute or
# in the Phobos UI.
resource "phobos_release_lifecycle" "example" {
  organization_id = "prn:organization:my-org"
  name            = "standard"
  hcl_data        = file("${path.module}/lifecycle.hcl")
}
