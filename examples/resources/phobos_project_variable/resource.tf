# A deployment variable for every environment of the project.
resource "phobos_project_variable" "region" {
  project_id    = "prn:project:my-org/my-project"
  key           = "region"
  value         = "eu-west-1"
  pipeline_type = "DEPLOYMENT"
}

# A deployment variable for one environment.
resource "phobos_project_variable" "prod_region" {
  project_id        = "prn:project:my-org/my-project"
  key               = "instance-count"
  value             = "3"
  pipeline_type     = "DEPLOYMENT"
  environment_scope = "prod"
}

# A runbook variable has no environment scope.
resource "phobos_project_variable" "runbook" {
  project_id    = "prn:project:my-org/my-project"
  key           = "notify-channel"
  value         = "ops"
  pipeline_type = "RUNBOOK"
}
