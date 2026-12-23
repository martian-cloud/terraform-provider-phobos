# An environment can be imported by its PRN, which is "prn:environment:"
# followed by the organization name, the project name and the environment name.
import {
  to = phobos_environment.example
  id = "prn:environment:my-org/my-project/production"
}

# The environment's ID also works as the id, shown by the "id" attribute or in
# the Phobos UI.
