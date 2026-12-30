resource "phobos_service_account" "example" {
  name            = "my-service-account"
  description     = "A service account for CI."
  organization_id = "prn:organization:my-org"

  oidc_trust_policies = [
    {
      issuer = "https://gitlab.com"
      bound_claims = {
        "sub" = "project_path:my-group/my-project:ref_type:branch:ref:main"
      }
    },
    {
      issuer            = "https://gitlab.com"
      bound_claims_type = "GLOB"
      bound_claims = {
        "sub" = "project_path:my-group/*"
      }
    }
  ]
}
