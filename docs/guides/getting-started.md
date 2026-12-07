---
page_title: "Getting started on AWS"
subcategory: "Guides"
description: |-
  Sync a secret from 1Password into AWS Secrets Manager and read it from an ECS task.
---

# Getting started on AWS

This guide syncs a database password from 1Password into AWS Secrets
Manager, then hands it to an ECS task. The same steps work with any other
source in place of 1Password.

## 1. Prepare credentials

**AWS.** Any credentials the AWS CLI can use will work. Locally that is
usually SSO:

```sh
aws sso login --profile prod
export AWS_PROFILE=prod
```

The identity needs the permissions listed on the
[`secretsync_aws_secret`](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/resources/aws_secret#iam-permissions)
page.

**1Password.** Create a
[service account](https://developer.1password.com/docs/service-accounts/)
with read access to the vault that holds the secret, and export its token:

```sh
export OP_SERVICE_ACCOUNT_TOKEN=ops_...
```

Using the environment variable, rather than the `service_account_token`
attribute, keeps the token out of Terraform state.

## 2. Write the configuration

```terraform
terraform {
  required_providers {
    secretsync = {
      source  = "geek0ps/secret-sync"
      version = "~> 0.3"
    }
    aws = {
      source = "hashicorp/aws"
    }
  }
}

resource "secretsync_aws_secret" "db" {
  name        = "prod/app/db"
  description = "Database credentials, synced from 1Password"
  region      = "eu-west-2"

  source {
    fields = {
      username = { onepassword = { secret_reference = "op://Infra/prod-db/username" } }
      password = { onepassword = { secret_reference = "op://Infra/prod-db/password" } }
    }
  }
}

output "db_secret_arn" {
  value = secretsync_aws_secret.db.arn
}
```

The `fields` source writes one JSON secret:
`{"username": "...", "password": "..."}`.

## 3. Apply

```sh
terraform init
terraform apply
```

Check the result:

```sh
aws secretsmanager get-secret-value --secret-id prod/app/db --query SecretString --output text
```

## 4. Use it from ECS

Give the task's execution role `secretsmanager:GetSecretValue` on the
secret, then reference individual keys in the container definition:

```terraform
resource "aws_ecs_task_definition" "app" {
  family                   = "app"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = aws_iam_role.execution.arn

  container_definitions = jsonencode([{
    name  = "app"
    image = "example/app:latest"
    secrets = [
      { name = "DB_USERNAME", valueFrom = "${secretsync_aws_secret.db.arn}:username::" },
      { name = "DB_PASSWORD", valueFrom = "${secretsync_aws_secret.db.arn}:password::" },
    ]
  }])
}
```

## 5. Rotate

Change the password in 1Password, then run `terraform plan`. The plan shows
`source_value_hash` changing on `secretsync_aws_secret.db`. Apply it, and
the new value is written as a new `AWSCURRENT` version. ECS tasks pick it up
the next time they start.

## Next steps

- [Sources](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/sources): read from Vault, SSM, GCP or Azure instead.
- [Syncing across AWS accounts](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/cross-account-aws).
- [Running in CI](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/running-in-ci) on a schedule, so rotations propagate without anyone running Terraform.
