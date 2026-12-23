# A VCS provider can be imported by its PRN, which is "prn:vcs_provider:"
# followed by the organization name, the project name for a project's VCS
# provider, and the VCS provider name.
import {
  to = phobos_vcs_provider.gitlab
  id = "prn:vcs_provider:my-org/gitlab"
}

# The VCS provider's ID also works as the id, shown by the "id" attribute or in
# the Phobos UI.
#
# Note: personal_access_token, oauth_client_id and oauth_client_secret are
# write-only and cannot be read back from Phobos, and oauth_authorization_url is
# only returned when the provider is first created. After importing, set the
# secrets in your configuration; the next apply sends them to Phobos.
resource "phobos_vcs_provider" "gitlab" {
  name                  = "gitlab"
  description           = "GitLab VCS provider."
  organization_id       = "prn:organization:my-org"
  type                  = "GITLAB"
  auth_type             = "ACCESS_TOKEN"
  url                   = "https://gitlab.example.com"
  personal_access_token = "<personal_access_token>"
}
