# Authentication and authorization

Enproxy deliberately separates two decisions:

1. An authentication module decides which credentials are accepted and may
   optionally restrict who can obtain or reuse those credentials.
2. A route policy decides which accepted identity may use a specific route and,
   where supported, destination.

Both use the ordered rule syntax from `lib/oauth/authorization`. `+` allows a
match immediately, `-` denies a match immediately, and `&` requires a match and
continues evaluating. Reaching the end without a matching `+` denies access.

## Inline and shared issuer policies

For a short policy used by one credential issuer, put the rules in
`authorized`:

```yaml
authenticationmodules:
  login:
    hosted:
      methods: [google]
      publicurl: https://app.example.com/login/
      allowrelativetargets: true
      cookiesecure: true
      # OAuth client and key fields omitted from this example.
    authorized:
      - -email:former-employee@example.com
      - '&domain:example.com'
      - +group:engineering
```

For a policy shared by more than one issuer, define it once and reference it:

```yaml
policies:
  employees:
    rules:
      - -email:former-employee@example.com
      - '&domain:example.com'
      - +group:engineering

authenticationmodules:
  login:
    hosted:
      methods: [google]
      publicurl: https://app.example.com/login/
      allowrelativetargets: true
      cookiesecure: true
      # OAuth client and key fields omitted from this example.
    policy: employees
```

`authorized` and `policy` are mutually exclusive. If both are omitted, any
identity successfully produced by that authentication module is accepted.
Issuer policies support identity matchers only: `user`, `email`, `domain`, and
`group`.

## Route policies

A protected route can reference another shared policy. A policy named `default`
is selected implicitly by protected routes that omit `policy`; otherwise an
omitted route policy accepts any identity already accepted by its authentication
module. NASSH is the exception: a protected NASSH route always requires either
an explicit policy or `policies.default`.

```yaml
policies:
  employees:
    rules:
      - '&domain:example.com'
      - +group:engineering
  application:
    rules:
      - '&dest-protocol:https'
      - '&dest-domain:backend.example.net'
      - '&dest-port:443'
      - +group:engineering

authenticationmodules:
  login:
    hosted:
      methods: [google]
      publicurl: https://app.example.com/login/
      allowrelativetargets: true
      cookiesecure: true
      # OAuth client and key fields omitted from this example.
    policy: employees

mapping:
  - from:
      host: app.example.com
      path: /login/
    auth: public
    module: login
    target:
      authentication:
        productname: Example
  - from:
      host: app.example.com
      path: /
    auth: login
    policy: application
    target:
      proxy:
        to: https://backend.example.net
```

The login route is public because it is the place users obtain credentials. The
hosted module's `employees` policy protects credential issuance and session
reuse; the application's `application` policy protects the backend route.

## Destination matcher availability

| Route target | Destination facts |
| --- | --- |
| NASSH | `dest-protocol`, `dest-domain`, `dest-ip`, and `dest-port` |
| HTTP proxy | `dest-protocol`, `dest-domain`, and `dest-port`; `dest-ip` only when the resolved configured backend URL contains an IP literal |
| Control, metrics, authentication UI | None |

For NASSH, the hostname is resolved before authorization and every returned IP
address must be allowed. For an HTTP hostname backend, use `dest-domain`.
Enproxy intentionally does not resolve a hostname merely to satisfy `dest-ip`,
because authorizing one DNS answer while the reverse proxy later connects to
another would be misleading. Use an IP-literal backend if an HTTP route must be
restricted by IP.

Enproxy validates these capabilities when parsing or graphically editing the
configuration. For example, a `dest-ip` policy combined with
`https://backend.example.net` is rejected with guidance to use `dest-domain`.

## Failures

An authorizer returns `authorization.ErrDenied` only for a conclusive policy
denial. Other errors mean that authorization could not be evaluated, such as a
database outage. Enproxy fails closed in both cases but keeps them observable:

- HTTP authentication parsing errors return 400, policy denials return 403, and
  operational authorization failures return 503.
- NASSH policy denials return 401, while operational authorization failures
  return 503 and increment a separate metric.
- The hosted authentication RPC reports denial as `PermissionDenied` and an
  operational failure as `Unavailable`. Its browser client retains the session
  cookie after `Unavailable`, so a transient outage does not sign the user out.

Response bodies are intentionally generic. Detailed errors are written to the
server log rather than exposed to clients.
