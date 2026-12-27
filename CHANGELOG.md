## 0.8.1 (2026-12-27)

### BUG FIXES (1 change)

- `desec_records` no longer fails if parts of `rrsets` are unknown during plan, e.g. a whole element,
  a value that depends on an unknown condition, or the `subname` of a record that was at the apex

## 0.8.0 (2026-12-27)

### IMPROVEMENTS (6 changes)

- `desec_token_policy` changes `subname` and `type` in place where deSEC allows it, so that the token
  no longer lacks its permissions for a moment

- The `desec_token` and `desec_tokens` data sources have the new attributes `mfa`, which tells login
  tokens from API tokens, and `user_override`

- TTLs above 86400, which deSEC rejects, are reported during plan

- The `desec_domain` and `desec_domains` data sources have a new `status` attribute, which tells
  whether the domain is delegated to deSEC correctly, and secured with DNSSEC

- New data source `desec_account`, which returns the domain limit of the account, among other things

- `max_age` and `max_unused_period` of tokens are validated during plan. The format is
  `[DD] [[HH:]MM:]ss`.

### BUG FIXES (7 changes)

- `desec_rrset` and `desec_records` no longer fail with an inconsistent result when deSEC returns a
  record in a different notation, e.g. uncompressed or uppercase `AAAA` addresses, uppercase `TLSA`
  digests, quoted `HTTPS` parameters, unquoted `CAA` values, or `LOC` records without precision

- `desec_token` no longer creates an unrestricted token for `allowed_subnets = []`. deSEC now
  receives the empty list, which denies access from everywhere.

- `desec_token` no longer fails with an inconsistent result for durations like `24:00:00`, or for IP
  addresses without a prefix length in `allowed_subnets`

- `desec_records` with `exclusive = true` no longer shows a diff on every plan when `CDS`, `CDNSKEY`
  or apex `NS` records are declared in `rrsets`. Removing declared `CDS` or `CDNSKEY` records from
  `rrsets` now deletes them.

- `desec_records` never deletes the apex `NS` RRset, not even on destroy, because the domain would
  stop working

- `desec_domain` accepts all names that deSEC accepts, including those with underscores, and has
  clearer errors for the others

- `max_retries` no longer counts the initial request, so that `0` disables retries instead of
  failing every request. The default of `5` now allows one more attempt than before.

### DOCUMENTATION (1 change)

- Correct the `OPENPGPKEY` example, the maximum length of token names, and the notes on rate limits,
  and describe how `auto_policy`, the zone apex in token policies, and `dedyn.io` domains behave

## 0.7.0 (2026-12-24)

### IMPROVEMENTS (3 changes)

- Add the opt-in provider setting `read_cache`. With `read_cache = true`, the provider reads all
  RRsets of a domain with one request instead of one request per RRset. See the new guide
  "Reducing API Requests" for the savings and when not to use it.

  **Note:** `read_cache` may become the default in a future release. You would then opt out with
  `read_cache = false`.

- With `read_cache = true`, the provider also reads all tokens with one request, and all policies
  of a token with one request, instead of one request per token or token policy.

- Add `expires_at` and `unused_expires_at` to the `desec_token` resource, data source and ephemeral
  resource, and to the `desec_tokens` data source. They show when a token reaches its maximum age,
  and when it expires if it isn't used again.

### BUG FIXES (1 change)

- Domains with more than 500 RRsets, and accounts with more than 500 domains, tokens or token
  policies, can now be listed. deSEC refused these requests because pagination was not requested.

## 0.6.4 (2026-11-06)

### BUG FIXES (1 change)

- `desec_rrset` and `desec_records` no longer fail with an inconsistent result when a TXT
  value contains a string longer than 255 characters, which deSEC splits into multiple strings

## 0.6.3 (2026-07-06)

### BUG FIXES (1 change)

- Fix identity handling

## 0.6.2 (2026-04-20)

### BUG FIXES (1 change)

- `desec_records` fix import regression

## 0.6.1 (2026-04-15)

### BUG FIXES (1 change)

- `desec_records` with `exclusive = false` no longer deletes unmanaged RRsets dropped from
  config or inherited via import

## 0.6.0 (2026-03-21)

### BREAKING CHANGES (1 change)

- Rename `*_record` to `*_rrset`

### IMPROVEMENTS (1 change)

- Add `openpgpkey_dane` function to support `OPENPGPKEY` record type

## 0.5.0 (2026-03-17)

### IMPROVEMENTS (1 change)

- Add functions to work with DNSSEC material

## 0.4.2 (2026-03-17)

### IMPROVEMENTS (1 change)

- Reorder guides in docs

## 0.4.1 (2026-03-17)

### IMPROVEMENTS (1 change)

- Add some guides to the docs

## 0.4.0 (2026-03-17)

### IMPROVEMENTS (1 change)

- Add new `desec_records` domain to manage a rrsets of a domain via zone file or rrsets. Optionally, it can be exclusive.
## 0.4.0 (2026-03-17)

### IMPROVEMENTS (1 change)

- Add new `desec_records` domain to manage a rrsets of a domain via zone file or rrsets. Optionally, it can be exclusive.

## 0.3.1 (2026-03-16)

### IMPROVEMENTS (1 change)

- docs: add examples for DNSSEC relevant outputs / attributes

## 0.3.0 (2026-03-16)

### IMPROVEMENTS (2 changes)

- resource/desec_domain: Reject bare unicode domains during plan
- functions: Add functions to convert IDN domains to ascii and to unicode (punycode)

## 0.2.2 (2026-03-12)

### IMPROVEMENTS (2 changes)

- api: Emit structured HTTP request/response trace logs via `TF_LOG_PROVIDER_DESEC=TRACE`
- docs: Improve `desec_zonefile` data source documentation

## 0.2.1 (2026-03-12)

### IMPROVEMENTS (1 change)

- docs: Add provider-level example showing how to create a domain and retrieve its deSEC nameservers via `data "desec_record"` for use in registrar settings

### BUG FIXES (1 change)

- fake server: Seed apex NS records (`ns1.desec.io.`, `ns2.desec.org.`) on domain creation, matching real deSEC API behaviour

## 0.2.0 (2026-03-12)

### IMPROVEMENTS (2 changes)

- Various bug fixes
- Provider attribute to serialize per-domain requests
- Improved rate limiting in API client

## 0.1.0 (2026-03-10)

Initial Release
