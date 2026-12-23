# An environment protection rule has no human-readable name, so it is imported
# by its ID, shown by the "id" attribute.
import {
  to = phobos_environment_rule.production
  id = "<environment-rule-id>"
}

# A PRN also works, but its last segment is the same rule ID, so it offers no
# advantage: "prn:environment_rule:my-org/<environment-rule-id>".
