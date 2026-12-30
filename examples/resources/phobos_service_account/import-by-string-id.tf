# A service account can be imported by its PRN, which is "prn:service_account:"
# followed by the organization name and the service account name. A project
# service account adds the project name after the organization name, and a
# global service account has the service account name only.
import {
  to = phobos_service_account.example
  id = "prn:service_account:my-org/my-service-account"
}

# The service account's ID also works as the id, shown by the "id" attribute or
# in the Phobos UI.
