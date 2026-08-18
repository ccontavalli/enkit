# Local authentication demo

`local-email.yaml` runs a localhost-only enproxy with:

- a hosted email sign-in UI at `http://localhost:18080/login/`;
- an authenticated control UI at `http://localhost:18080/control/`;
- an authenticated reverse proxy at `http://localhost:18080/`;
- issuer and route policies allowing `alice@example.com`; and
- protocol, IP, and port checks on the reverse-proxy destination.

It expects an HTTP backend on `127.0.0.1:18081` and an SMTP server on
`127.0.0.1:1025`. Mailpit is convenient because it also provides a browser
mailbox on port 8025.

Start the backend from the repository root:

```shell
python3 -m http.server 18081 --bind 127.0.0.1
```

Start Mailpit in another terminal:

```shell
docker run --rm --name enproxy-mailpit \
  -p 127.0.0.1:1025:1025 \
  -p 127.0.0.1:8025:8025 \
  axllent/mailpit:latest
```

Copy the configuration so graphical edits do not change the checked-in
example, then start enproxy in a third terminal:

```shell
cp proxy/enproxy/examples/local-email.yaml /tmp/enproxy-local-email.yaml

bazel run //proxy:enproxy -- \
  --config=/tmp/enproxy-local-email.yaml \
  --config-store-atomic=false \
  --config-missing=error \
  --http-address=127.0.0.1:18080 \
  --http-port=18080 \
  --auth-method=email \
  --auth-public-url=http://localhost:18080/login/ \
  --auth-cookie-secure=false \
  --auth-email-smtp-host=127.0.0.1 \
  --auth-email-smtp-port=1025 \
  --auth-email-from-address=login@local.test \
  --auth-email-resend-cooldown=0 \
  '--auth-authorized=+email:alice@example.com' \
  --log-console-level=info \
  --log-async=none
```

Open `http://localhost:18080/`, enter `alice@example.com`, then open Mailpit at
`http://localhost:8025/` and follow the login link. After login, both the
proxied backend and `http://localhost:18080/control/` are accessible.

Use `localhost`, rather than `127.0.0.1`, in the browser because the example's
route host and hosted authentication public URL intentionally include
`localhost:18080`.

Keys are generated at startup for this disposable demo. Restarting enproxy
therefore invalidates existing login links and cookies.
