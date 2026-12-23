# A plugin can be imported by its PRN, which is "prn:plugin:" followed by the
# organization name and the plugin name.
import {
  to = phobos_plugin.example
  id = "prn:plugin:my-org/my-plugin"
}

# The plugin's ID also works as the id, shown by the "id" attribute or in the
# Phobos UI.
resource "phobos_plugin" "example" {
  name            = "my-plugin"
  organization_id = "prn:organization:my-org"
  repository_url  = "https://gitlab.example.com/my-group/phobos-plugin-my-plugin"
  private         = true
}
