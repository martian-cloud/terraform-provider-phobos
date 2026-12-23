# An approval rule can be imported by its PRN, which is "prn:approval_rule:"
# followed by the organization name, the project name for a project rule, and
# the rule name.
import {
  to = phobos_approval_rule.production
  id = "prn:approval_rule:my-org/production"
}

# The rule's ID also works as the id, shown by the "id" attribute.
