---
page_title: "Syncing across AWS accounts"
subcategory: "Guides"
description: |-
  Copy secrets between AWS accounts and regions with assume_role_arn, and the IAM roles it needs.
---

# Syncing across AWS accounts

In a multi-account AWS Organization, secrets often live in a central
security or shared-services account while workloads run in separate
accounts. The `aws_secretsmanager` and `aws_ssm` sources, and the
`secretsync_aws_secret` and `secretsync_aws_ssm_parameter` resources, each
take `assume_role_arn`. The provider assumes that role with STS before
calling AWS, so one Terraform run can read from one account and write to
another.

```terraform
resource "secretsync_aws_secret" "replica" {
  name            = "prod/db/credentials"
  region          = "eu-west-2"
  assume_role_arn = "arn:aws:iam::222222222222:role/secret-writer"

  source {
    aws_secretsmanager {
      secret_id       = "prod/db/credentials"
      region          = "us-east-1"
      assume_role_arn = "arn:aws:iam::111111111111:role/secret-reader"
    }
  }
}
```

Here Terraform runs as an identity in a third account (for example a CI role
in a tooling account, 999999999999). It needs `sts:AssumeRole` on both roles.
Sessions are named `terraform-secret-sync`, which shows in CloudTrail.

## Reader role, in the source account (111111111111)

Trust policy:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": { "AWS": "arn:aws:iam::999999999999:role/terraform-ci" },
    "Action": "sts:AssumeRole"
  }]
}
```

Permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "secretsmanager:GetSecretValue",
      "Resource": "arn:aws:secretsmanager:us-east-1:111111111111:secret:prod/db/*"
    },
    {
      "Effect": "Allow",
      "Action": "kms:Decrypt",
      "Resource": "arn:aws:kms:us-east-1:111111111111:key/<key id>"
    }
  ]
}
```

The `kms:Decrypt` statement is only needed if the secret uses a customer
managed key.

## Writer role, in the destination account (222222222222)

The trust policy is the same as the reader's. Permissions:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "secretsmanager:CreateSecret",
      "secretsmanager:UpdateSecret",
      "secretsmanager:RestoreSecret",
      "secretsmanager:TagResource",
      "secretsmanager:UntagResource",
      "secretsmanager:DeleteSecret"
    ],
    "Resource": "arn:aws:secretsmanager:eu-west-2:222222222222:secret:prod/*"
  }]
}
```

## Why copy instead of sharing?

Secrets Manager can also share a secret across accounts with a resource
policy and a customer managed KMS key. That keeps one copy, but every
consumer must know the other account's ARN, the KMS key policy must allow
each consumer, and ECS `valueFrom` and the Lambda extension have to call
across accounts and regions at start-up.

Copying gives each account its own secret, in its own region, encrypted with
its own key. Workloads read a local secret, and an outage or a mistaken
policy change in the source account doesn't stop them starting.

## Regions

`region` is set separately on the source and the destination, so the same
pattern copies a secret to a second region for disaster recovery. Secrets
Manager's built-in replication does that too, but only within one account.
