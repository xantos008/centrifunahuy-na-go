# Multiple client JWKS providers (beta)

Enable this mode to accept JWTs from several identity providers, or to use different signing keys for services that share an issuer. For example, the following configuration checks the audience to distinguish mobile and web clients.

```json
{
  "client": {
    "token": {
      "jwks": {
        "enabled": true,
        "providers": [
          {"name": "mobile", "enabled": true, "issuer": "accounts", "audience": "mobile", "endpoint": "https://mobile.example/keys"},
          {"name": "web", "enabled": true, "issuer": "accounts", "audience": "web", "endpoint": "https://web.example/keys", "labels_from_claim": [{"key": "tier", "value": "account.tier"}]}
        ]
      }
    }
  }
}
```

With this configuration, a JWT with `iss=accounts` and audiences `["web","mobile"]` must carry a valid mobile signature. The verifier uses the first matching enabled provider in configuration order. An issuer used by a single active provider may omit its audience. Each active provider sharing an issuer needs a distinct nonempty audience. Provider names are unique across the full list and contain at least two ASCII letters, digits or underscores.

Each provider owns its key cache and TLS settings. Configure `tls.enabled` and `tls.server_ca_pem` on a provider that needs a private CA. A token must verify with the selected provider even when the development signature-skip option is set. Static signing keys are ignored. An unknown route or an empty list of active providers rejects the token. Enabling this mode alongside `jwks_public_endpoint` fails configuration validation. Global issuer and audience constraints still apply.

The selected provider supplies the complete lists of metadata and label mappings for a connection. Specify `meta_from_claim` and `labels_from_claim` on each provider that needs them. Direct claims remain available. [Connection labels and metadata](connection-labels.md)

Subscription tokens use the connection verifier by default. To give them separate signing authorities, set `client.subscription_token.enabled` and configure `client.subscription_token.jwks`. A separate subscription provider accepts the same endpoint, issuer, audience and TLS options. Claim mappings belong to connection providers.

## Fetch policy

Provider endpoints use fixed HTTPS URLs. Both client JWKS modes use a one-second HTTP timeout, same-origin redirects and a 1 MiB decoded response limit. Only signing keys are usable. The key cache refreshes on lookup after five minutes. An unknown key can trigger a refetch once per five seconds. A failed refresh can continue using a previously fetched key. Without a usable cached key an endpoint failure is temporary.

Set `client.token.jwks_block_private_ips` to check each resolved address immediately before connecting. It rejects private, loopback, link-local, multicast, unspecified and shared IPv4 addresses. This option defaults to false to support private identity providers. Separate subscription verifiers have an independent `client.subscription_token.jwks_block_private_ips` setting.
