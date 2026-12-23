# A pipeline schedule can be imported by its ID, shown by the "id" attribute or in
# the Phobos UI. Its PRN, "prn:pipeline_schedule:" followed by the organization
# name, the project name and the ID, also works.
import {
  to = phobos_pipeline_schedule.example
  id = "GJRTIYRWGRSWELJYMYZGILJUMIZDKLLBGVSDOLJTGRQTIOBWMUYGCOJYHFPVAUY"
}

resource "phobos_pipeline_schedule" "example" {
  project_id           = "prn:project:my-org/my-project"
  name                 = "nightly-cleanup"
  pipeline_template_id = "prn:pipeline_template:my-org/my-project/cleanup/1.0.0"
  pipeline_type        = "RUNBOOK"
  cron_expression      = "0 2 * * *"
}
