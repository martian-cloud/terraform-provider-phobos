# The registry entry for a plugin. Its versions are published with the Phobos
# CLI ("phobos plugin upload-version").
resource "phobos_plugin" "example" {
  name            = "my-plugin"
  organization_id = "prn:organization:my-org"
  repository_url  = "https://gitlab.example.com/my-group/phobos-plugin-my-plugin"
  private         = true
}
