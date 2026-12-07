# Build one Kubernetes Secret from several stores. With fields, each field
# becomes its own key in the Secret's data.
resource "secretsync_kubernetes_secret" "db" {
  namespace          = "apps"
  name               = "db"
  kubeconfig_context = "arn:aws:eks:eu-west-2:111111111111:cluster/prod"

  source {
    fields = {
      username = { aws_ssm = { name = "/prod/db/username" } }
      password = { gcp_secret_manager = { project = "my-project", secret = "db-credentials", json_key = "password" } }
      host     = { literal = "db.internal" }
      url      = { template = "postgres://$${username}:$${password}@$${host}:5432/app" }
    }
  }
}
