---
page_title: "Combining values with fields"
subcategory: "Guides"
description: |-
  Build one secret from several sources, fixed values and templates.
---

# Combining values with fields

A `source` can read one value, or use `fields` to build a JSON object from
several. Each field is resolved on its own, so one secret can combine values
from different stores:

```terraform
resource "secretsync_aws_secret" "db" {
  name = "prod/app/db"

  source {
    fields = {
      username = { aws_ssm = { name = "/prod/db/username" } }
      password = { vault = { path = "prod/db", key = "password" } }
      host     = { literal = "db.internal" }
      port     = { literal = "5432" }
      url      = { template = "postgres://$${username}:$${password}@$${host}:$${port}/app" }
    }
  }
}
```

This writes:

```json
{
  "username": "app",
  "password": "...",
  "host": "db.internal",
  "port": "5432",
  "url": "postgres://app:...@db.internal:5432/app"
}
```

`secretsync_kubernetes_secret` is the exception: it writes each field as its
own key in the Secret instead of one JSON value.

## Field kinds

Each entry sets exactly one of:

| Kind | Value |
|---|---|
| A source (`onepassword`, `bitwarden`, `aws_secretsmanager`, `aws_ssm`, `vault`, `gcp_secret_manager`, `azure_key_vault`) | Read from that store, with the same attributes as in the [Sources guide](https://registry.terraform.io/providers/geek0ps/secret-sync/latest/docs/guides/sources). Inside `fields`, write them as attributes: `{ aws_ssm = { name = "..." } }`. |
| `literal` | A fixed string, used as-is. For values that aren't secret, such as a host name or protocol. |
| `template` | A string built from other fields, using `${name}` placeholders. |

## Templates

- Write `$${name}` in your `.tf` files. A single `$` would make Terraform
  try to interpolate `${name}` itself and fail.
- A template can reference source fields and `literal` fields in the same
  map. It cannot reference another `template` field: all other fields are
  resolved first, then all templates, so the result never depends on map
  ordering.
- Referencing a field that doesn't exist fails the plan with
  `references unresolved field(s): name`.
- Values are inserted as they are, with no escaping. Make sure the result is
  still valid for its format; for example, a password containing `@` or `/`
  will break a URL.

## When to use fields

- **One secret per application.** ECS can pick single keys out of a JSON
  secret (`<arn>:password::`), so one secret with all of an app's settings is
  easier to manage and cheaper than one secret per value.
- **Connection strings.** Build a JDBC URL, a Kafka JAAS config or a Redis
  URL from parts that are stored separately.
- **Migrating stores.** Read some fields from the old store and some from
  the new one while you move them across.
