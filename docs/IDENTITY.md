# Operator identity provider integration

The API supports OpenID Connect authorization-code login for the operator UI.
It uses PKCE, state and nonce checks, verifies the provider-signed ID token,
and then issues the existing server-side operator session. Configure one
trusted issuer and map exact `groups` claim values to `admin` and/or `viewer`.
Users with no mapped group are denied. Tenant API keys remain separate machine
credentials.

For machine integrations, use expiring tenant service keys with explicit
permissions. See [the client guide](CLIENT_GUIDE.md#scoped-service-keys).

Register `https://queue.example.com/api/v1/oidc/callback` as the provider's
redirect URI. Configure the API with:

| Variable | Purpose |
|---|---|
| `OIDC_ISSUER_URL` | Discovery issuer URL; HTTPS required outside localhost |
| `OIDC_CLIENT_ID` | Registered client ID |
| `OIDC_CLIENT_SECRET` | Confidential client secret, from a secret store |
| `OIDC_REDIRECT_URL` | Exact registered callback URL |
| `OIDC_ADMIN_GROUP` | Exact group granting operator write access |
| `OIDC_VIEWER_GROUP` | Exact group granting read-only access |
| `OIDC_REQUIRE_SSO=true` | Disables local username/password login |

The login page shows **Sign in with your organization** when OIDC is
configured. The callback path is `GET /api/v1/oidc/callback`; the start path is
`GET /api/v1/oidc/login`. The ID token must contain a `groups` string array
and a stable `sub`. The operator's session identity is `oidc:<sub>`. Set the
group claim on the identity-provider application before turning on required
SSO. `OIDC_REQUIRE_SSO=true` is recommended for normal production operation.

For the Helm chart, set the non-secret variables under `env` and put the
client secret in the existing Kubernetes Secret as `oidc-client-secret`. With
NetworkPolicies enabled, set `networkPolicy.oidcEgressCIDRs` to the ranges of
the provider's discovery, token, and JWKS endpoints and set
`networkPolicy.oidcEgressPort` if it is not 443. Confirm the provider's IP
ranges and CNI behavior before deployment.

Group changes are reflected when a new application session is issued. Existing
sessions last up to `SESSION_TTL_SECONDS` (8 hours by default) unless the user
logs out or an operator revokes the session. Choose a shorter TTL when rapid
access revocation is required. Provider logout does not currently revoke an
already-issued application session.
