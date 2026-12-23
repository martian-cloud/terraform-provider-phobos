resource "phobos_agent_service_account_assignment" "example" {
  agent_id           = phobos_agent.example.id
  service_account_id = phobos_service_account.example.id
}
