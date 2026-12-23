# Using a static token
provider "phobos" {
  host         = "<phobos_api_host>"
  static_token = "<static_token>"
}

# # Using a service account
# provider "phobos" {
#   host                  = "<phobos_api_host>"
#   service_account_id    = "<service_account_id>"
#   service_account_token = "<service_account_token>"
# }
