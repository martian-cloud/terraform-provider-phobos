# A GitLab VCS provider of an organization, authenticated with an access token.
# Phobos checks the token against the VCS host when the provider is created.
resource "phobos_vcs_provider" "gitlab" {
  name                  = "gitlab"
  description           = "GitLab VCS provider."
  organization_id       = "prn:organization:my-org"
  type                  = "GITLAB"
  auth_type             = "ACCESS_TOKEN"
  url                   = "https://gitlab.example.com"
  personal_access_token = var.gitlab_token
}

# A GitHub VCS provider of a project, authenticated with an OAuth application.
# After create, open oauth_authorization_url in a browser to authorize Phobos.
resource "phobos_vcs_provider" "github" {
  name                = "github"
  project_id          = "prn:project:my-org/my-project"
  type                = "GITHUB"
  auth_type           = "OAUTH"
  oauth_client_id     = var.github_client_id
  oauth_client_secret = var.github_client_secret
  extra_oauth_scopes  = ["read:org"]
}

output "github_authorization_url" {
  value = phobos_vcs_provider.github.oauth_authorization_url
}

variable "gitlab_token" {
  type      = string
  sensitive = true
}

variable "github_client_id" {
  type      = string
  sensitive = true
}

variable "github_client_secret" {
  type      = string
  sensitive = true
}
