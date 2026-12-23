resource "phobos_environment" "example" {
  name        = "production"
  description = "The production AWS account."
  project_id  = "prn:project:my-org/my-project"
}
