# An organization release lifecycle, usable by every project in the organization.
resource "phobos_release_lifecycle" "example" {
  organization_id = "prn:organization:my-org"
  name            = "standard"
  hcl_data        = file("${path.module}/lifecycle.hcl")
}

# A project release lifecycle.
resource "phobos_release_lifecycle" "project_example" {
  project_id = "prn:project:my-org/my-project"
  name       = "hotfix"
  hcl_data   = <<-EOT
    stage "prod" {
      deployment {
        environment = "prod"
      }
    }
  EOT
}
