---
page_title: "4. Reducing API Requests"
subcategory: ""
description: |-
  Stay within deSEC's rate limits when you manage many DNS records.
---

# Reducing API Requests

Before Terraform can show you a plan, it asks deSEC for the current state of every resource.
By default that's one request per `desec_rrset`: if you manage 200 records, every plan sends
200 requests.

deSEC [limits](https://desec.readthedocs.io/en/latest/rate-limits.html) how many requests an
account may send. At the time of writing, these are the limits that matter for reading records:

- **50 per minute.** With more records than that, plans get slow, because the provider has to
  wait.
- **2000 per day**, shared by everything that uses your account, such as dynamic DNS updates
  or certificate renewals. Ten plans with 200 records use up all of it.

Tokens and token policies have limits of their own: 50 requests per minute and **600 per hour**.

## Turn on the read cache

```terraform
provider "desec" {
  read_cache = true
}
```

The provider now asks deSEC for all records of a domain at once, keeps the answer in memory
until the run ends, and looks up each `desec_rrset` there. You don't need to change your
resources or your state, and plans look the same as before. Tokens and token policies are read the
same way, with one request for all tokens and one for the policies of each token. That
helps most if your tokens have several policies each.

~> **This setting is opt-in for now, but may become the default in a future release.** You would
then opt out with `read_cache = false`. If the read cache causes trouble in your setup, please
[open an issue](https://github.com/timofurrer/terraform-provider-desec/issues).

## What you save

| Your configuration            | Requests per plan without | Requests per plan with |
|-------------------------------|--------------------------:|-----------------------:|
| 1 domain with 50 records      |                        51 |                      2 |
| 3 domains with 50 records each |                      153 |                      6 |
| 1 domain with 600 records     |                       601 |                      4 |

The numbers include one request for each `desec_domain`. deSEC returns up to 500 records at a
time, so larger domains need a few requests more.

`terraform apply` saves the same amount, because it starts with a plan. Applying a saved plan
file doesn't read your records again, so there is nothing to save.

The read cache only helps with reading. Creating, changing and deleting records takes as many
requests as before. To write many records with a single request, use
[`desec_records`](../resources/records).

## Do I need to lower `-parallelism`?

No. Terraform starts one provider process for each `provider "desec"` block and sends all
requests to it, no matter how many resources it works on in parallel. If several records are read
at the same time, the first one fetches the list and the others wait for it. The number of
requests is the same with `-parallelism=1` and `-parallelism=50`.

## How long is the cache kept?

Only for the current plan or apply, and only in memory. Every run starts with an empty cache, so
changes that somebody made in the deSEC web interface show up in your next plan as usual.

Each `provider "desec"` block has its own cache. Nothing is shared between provider aliases,
tokens or runs. If two aliases manage records of the same domain, each of them fetches the list
once.

When the provider changes a record, it forgets what it knows about that domain and asks deSEC
again the next time. It does the same for tokens and token policies. And before it tells Terraform
that something no longer exists, it always checks with deSEC.

## When to leave it off

Leave the read cache off if something else changes your records **while Terraform is running** and
you need to see that change **in the same run**. For example:

- A `local-exec` provisioner or another provider changes a record, and a `desec_rrset` data source
  reads it afterwards.
- One provider alias changes a record, and a data source that uses another alias reads it
  afterwards.

In these cases the data source may return the value from before the change.

It also doesn't pay off if you manage only one or two records of a domain that has thousands:
fetching the whole list then takes more requests than reading your records one by one.

## What is cached

| Read by                                                          | Cached |
|------------------------------------------------------------------|--------|
| `desec_rrset` (resource and data source)                         | Yes    |
| `desec_records`                                                  | Yes    |
| `desec_rrsets` data source and list resource without filters      | Yes    |
| `desec_rrsets` data source and list resource with `type` or `subname` | No |
| `desec_token` and `desec_token_policy` (resource and data source) | Yes    |
| `desec_tokens` and `desec_token_policies` data sources, `desec_token` and `desec_token_policy` list resources | No |
| Domains and zone files                                           | No     |

`desec_records` with `exclusive = true` always asks deSEC before it deletes records you haven't
declared.

## See it at work

Run Terraform with `TF_LOG_PROVIDER=TRACE` to log every request the provider sends:

```shell
TF_LOG_PROVIDER=TRACE terraform plan 2>&1 | grep -c "sending API request"
```
