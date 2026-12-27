# Retrieve all tokens in the account
data "desec_tokens" "all" {}

# Output all token names
output "token_names" {
  value = [for t in data.desec_tokens.all.tokens : t.name]
}

# Output names of all currently valid tokens
output "valid_token_names" {
  value = [for t in data.desec_tokens.all.tokens : t.name if t.is_valid]
}

# Output names of all tokens that reach their max_age within the next 30 days
output "expiring_token_names" {
  value = [
    for t in data.desec_tokens.all.tokens : t.name
    if t.expires_at == null ? false : timecmp(t.expires_at, timeadd(plantimestamp(), "720h")) <= 0
  ]
}

# Output names of all API tokens, without the tokens of web interface logins
output "api_token_names" {
  value = [for t in data.desec_tokens.all.tokens : t.name if t.mfa == null]
}
