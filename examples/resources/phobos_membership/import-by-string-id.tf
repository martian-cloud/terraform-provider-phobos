# A membership has no human-readable name, so it is imported by its ID, shown by
# the "id" attribute.
import {
  to = phobos_membership.deployer
  id = "<membership-id>"
}

# A PRN also works, but its last segment is the same membership ID, so it offers
# no advantage: "prn:membership:my-org/my-project/<membership-id>".
