# Only release managers and the production lifecycle can deploy to an
# environment named "production" in any project of the organization.
resource "phobos_environment_rule" "production" {
  organization_id       = "prn:organization:my-org"
  environment_name      = "production"
  role_ids              = ["prn:role:release_manager"]
  release_lifecycle_ids = [phobos_release_lifecycle.production.id]
}
