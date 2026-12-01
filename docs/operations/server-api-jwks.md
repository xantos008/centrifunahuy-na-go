# Bearer authentication for the server API

Use `http_api.jwks` to authenticate HTTP API calls with JWTs signed by your identity provider. The gRPC API takes the same options under `grpc_api.jwks`. Each transport has its own verifier and key cache. For example, this configuration requires the issuer, audience and scope on HTTP requests.

```json
{
  "http_api": {
    "jwks": {
      "enabled": true,
      "endpoint": "https://id.example/api-keys",
      "issuer": "https://id.example",
      "audience": "server-api",
      "scope": "api:call"
    }
  }
}
```

Send `Authorization: Bearer <JWT>` over HTTP or `authorization: Bearer <JWT>` in gRPC metadata. The token must use a supported RSA, ECDSA or Ed25519 signature and a `kid` identifying a signing key marked `"use":"sig"`. A configured audience can match a single value or a member of the JWT audience array. The required scope can match one item of a space-separated string or an array of strings. The verifier checks expiration and not-before claims when present, with one second of clock tolerance.

A valid server API token permits all server API methods. Use a distinct signing authority or claims specific to server API callers. An end-user token signed by a trusted key that satisfies the configured issuer, audience and scope checks carries the same access.

During migration, an API key and a JWKS endpoint can be configured together. A request presenting a Bearer credential is decided by that credential alone. Requests without one use the configured API key. Enabling JWKS on gRPC requires authentication even when the API key is empty. The gRPC reflection service uses the same policy when enabled. Setting HTTP insecure mode alongside enabled HTTP JWKS fails startup validation.

Invalid credentials produce HTTP 401 or gRPC `Unauthenticated`. If a key fetch fails and the server has no usable cached key, the request receives HTTP 503 or gRPC `Unavailable`. A successful key refresh removes retired keys. Each request checks the cached token’s time bounds and the current key. Repeated tokens are signature-verified at least once per minute.

Use a fixed HTTPS endpoint. The standard `tls` object supports private trust roots and client certificates. The shared fetcher limits redirects to the original origin and decoded responses to 1 MiB. Set `block_private_ips` inside the transport’s `jwks` object to enable dial-time address restrictions. Like other HTTP and gRPC API listener credentials, server API JWKS configuration changes take effect after restart. [Fetch policy](jwks-providers.md#fetch-policy)
