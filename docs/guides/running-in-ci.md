---
page_title: "Running in CI"
subcategory: "Guides"
description: |-
  Run syncs from GitHub Actions on a schedule, with OIDC to AWS and no long-lived AWS keys.
---

# Running in CI

Because the provider only notices a source change when Terraform runs, a
scheduled run is what turns it into a sync. This guide uses GitHub Actions
with OIDC, so there are no long-lived AWS keys to store.

## 1. Let GitHub Actions assume an AWS role

Create an IAM OIDC provider for `token.actions.githubusercontent.com`, and a
role whose trust policy only accepts your repository's main branch:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {
      "Federated": "arn:aws:iam::123456789012:oidc-provider/token.actions.githubusercontent.com"
    },
    "Action": "sts:AssumeRoleWithWebIdentity",
    "Condition": {
      "StringEquals": {
        "token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
        "token.actions.githubusercontent.com:sub": "repo:my-org/secrets-config:ref:refs/heads/main"
      }
    }
  }]
}
```

Attach the permissions your resources need (see each resource page), and
`s3:*Object` and `s3:ListBucket` on your state bucket.

## 2. Store the source credentials

Add the source's token as a repository secret, for example
`OP_SERVICE_ACCOUNT_TOKEN` for 1Password or `BWS_ACCESS_TOKEN` for
Bitwarden. Sources in AWS need nothing extra: they use the OIDC role. Vault
can use AWS IAM auth with the same role, so it needs nothing extra either.

## 3. The workflow

```yaml
name: secret-sync

on:
  push:
    branches: [main]
  schedule:
    - cron: "0 * * * *" # hourly: picks up rotations in the source
  workflow_dispatch:

permissions:
  id-token: write
  contents: read

concurrency: secret-sync

jobs:
  apply:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: aws-actions/configure-aws-credentials@v4
        with:
          role-to-assume: arn:aws:iam::123456789012:role/secret-sync-ci
          aws-region: eu-west-2

      - uses: hashicorp/setup-terraform@v3

      - run: terraform init -input=false
      - run: terraform apply -input=false -auto-approve
        env:
          OP_SERVICE_ACCOUNT_TOKEN: ${{ secrets.OP_SERVICE_ACCOUNT_TOKEN }}
```

`concurrency` stops two runs applying at once. Use a state backend with
locking (S3 with `use_lockfile = true`) as well.

## Other CI systems

The same pattern works anywhere:

| Where Terraform runs | AWS credentials | Other sources |
|---|---|---|
| GitLab CI | OIDC with `id_tokens` and `AssumeRoleWithWebIdentity` | CI/CD variables, masked and protected |
| Pod on EKS (Atlantis, Argo Workflows) | IRSA or EKS Pod Identity | Kubernetes Secret as environment variables, or Vault with AWS IAM auth |
| ECS task or EC2 | Task role or instance profile | Vault with AWS IAM auth, or an SSM parameter read by `aws_ssm` |
| Google Cloud | Workload identity federation to AWS | Application Default Credentials for `gcp_secret_manager` |

## Plan-only jobs

A pull request job that only runs `terraform plan` doesn't need source
credentials. Without them, each resource warns that its source wasn't read
and the plan assumes nothing changed upstream; changes to the configuration
itself still show. The apply job does need them.

## Keep plaintext tokens out of state

Pass source tokens as environment variables, as above, rather than as
attributes such as `service_account_token`. Attributes are saved in state,
environment variables are not.
