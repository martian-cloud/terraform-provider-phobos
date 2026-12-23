# Creating an organization needs a system administrator with admin mode active.
resource "phobos_organization" "example" {
  name        = "my-org"
  description = "An organization."
}
