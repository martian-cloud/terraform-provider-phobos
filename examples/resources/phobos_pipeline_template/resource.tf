# One resource per version. Adding a version creates it beside the others; remove a
# version from the map only when no pipeline or enabled schedule uses it.
locals {
  deploy_versions = {
    "1.0.0" = "${path.module}/deploy-1.0.0.hcl"
    "1.1.0" = "${path.module}/deploy-1.1.0.hcl"
  }
}

resource "phobos_pipeline_template" "deploy" {
  for_each = local.deploy_versions

  project_id       = "prn:project:my-org/my-project"
  name             = "deploy"
  semantic_version = each.key
  hcl_data         = file(each.value)
  visibility       = "ORGANIZATION"
  labels = {
    team = "platform"
  }
}

# A single resource, for a template no pipeline has run from: create_before_destroy creates
# the new version and moves the schedules that use it before it deletes the old version.
resource "phobos_pipeline_template" "smoke_test" {
  project_id       = "prn:project:my-org/my-project"
  name             = "smoke-test"
  semantic_version = "2.0.0"
  hcl_data         = file("${path.module}/smoke-test.hcl")

  lifecycle {
    create_before_destroy = true
  }
}
