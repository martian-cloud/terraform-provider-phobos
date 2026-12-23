# A service account that is a developer in a project.
resource "phobos_membership" "deployer" {
  service_account_id = phobos_service_account.deployer.id
  role_id            = "prn:role:developer"
  project_id         = "prn:project:my-org/my-project"
}

# A user who can view everything in an organization.
resource "phobos_membership" "auditor" {
  user_id         = "prn:user:auditor"
  role_id         = "prn:role:viewer"
  organization_id = "prn:organization:my-org"
}
