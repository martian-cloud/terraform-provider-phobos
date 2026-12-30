# Two approvals from the release managers, a team, or a service account.
resource "phobos_approval_rule" "production" {
  organization_id     = "prn:organization:my-org"
  name                = "production"
  description         = "Approvals for production deployments."
  approvals_required  = 2
  user_ids            = ["prn:user:alice", "prn:user:bob"]
  team_ids            = ["prn:team:release-managers"]
  service_account_ids = [phobos_service_account.approver.id]
}
