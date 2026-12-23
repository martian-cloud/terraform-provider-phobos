# A runbook that runs every night at 02:00 Warsaw time.
resource "phobos_pipeline_schedule" "nightly" {
  project_id           = "prn:project:my-org/my-project"
  name                 = "nightly-cleanup"
  description          = "Removes stale resources."
  pipeline_template_id = phobos_pipeline_template.cleanup.id
  pipeline_type        = "RUNBOOK"
  cron_expression      = "0 2 * * *"
  cron_timezone        = "Europe/Warsaw"

  variables = [
    { key = "dry_run", value = "false", category = "HCL" },
    { key = "LOG_LEVEL", value = "info", category = "ENVIRONMENT" },
  ]
}

# A deployment that runs once.
resource "phobos_pipeline_schedule" "launch" {
  project_id           = "prn:project:my-org/my-project"
  name                 = "launch"
  pipeline_template_id = "prn:pipeline_template:my-org/my-project/deploy/1.0.0"
  pipeline_type        = "DEPLOYMENT"
  environment_name     = "prod"
  scheduled_at         = "2030-01-01T09:00:00+01:00"
}
