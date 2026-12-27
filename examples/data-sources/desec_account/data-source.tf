data "desec_account" "current" {}

# Warn before the account runs out of domains
check "domain_limit" {
  assert {
    condition     = data.desec_account.current.domains_under_management < data.desec_account.current.limit_domains
    error_message = "The deSEC account has reached its limit of ${data.desec_account.current.limit_domains} domains."
  }
}
