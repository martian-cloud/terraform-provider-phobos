resource "phobos_pipeline_template" "example" {
  project_id       = "prn:project:my-org/my-project"
  name             = "deploy"
  semantic_version = "1.0.0"
  hcl_data         = file("${path.module}/deploy.hcl")
  visibility       = "ORGANIZATION"
  labels = {
    team = "platform"
  }
}
