# A project variable is imported by the project's ID, a "/", then
# "<pipeline_type>:<environment_scope>:<key>". The project's ID is shown by the
# phobos_project "id" attribute or in the Phobos UI; a project PRN cannot be used
# here because it contains "/" itself. A RUNBOOK variable has an empty
# environment scope, for example "<project_id>/RUNBOOK::notify-channel".
import {
  to = phobos_project_variable.region
  id = "<project_id>/DEPLOYMENT:*:region"
}

resource "phobos_project_variable" "region" {
  project_id    = "prn:project:my-org/my-project"
  key           = "region"
  value         = "eu-west-1"
  pipeline_type = "DEPLOYMENT"
}
