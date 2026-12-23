resource "phobos_agent" "example" {
  name              = "my-agent"
  description       = "An agent for a Kubernetes cluster."
  organization_id   = "prn:organization:my-org"
  run_untagged_jobs = false
  tags              = ["kubernetes", "us-east-2"]
  job_limit         = 10
}
