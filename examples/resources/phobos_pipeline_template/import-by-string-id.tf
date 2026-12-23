# A pipeline template can be imported by its PRN, which is "prn:pipeline_template:"
# followed by the organization name, the project name, the template name and the
# semantic version.
import {
  to = phobos_pipeline_template.example
  id = "prn:pipeline_template:my-org/my-project/deploy/1.0.0"
}

# The pipeline template's ID also works as the id, shown by the "id" attribute or
# in the Phobos UI.
resource "phobos_pipeline_template" "example" {
  project_id       = "prn:project:my-org/my-project"
  name             = "deploy"
  semantic_version = "1.0.0"
  hcl_data         = file("${path.module}/deploy.hcl")
}
