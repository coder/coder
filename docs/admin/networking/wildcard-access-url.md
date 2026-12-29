---
title: Wildcard access URLs
description: Configure a wildcard access URL to enable port forwarding, web IDEs, and app previews.
---

Wildcard access URLs unlock Coder's full potential for modern development workflows.
While optional for basic SSH usage, this feature becomes essential when teams need web applications, development previews, or browser-based tools.
**Wildcard access URLs are essential for many development workflows in Coder** - Web IDEs (code-server, VS Code Web, JupyterLab) and some development frameworks work significantly better with subdomain-based access rather than path-based URLs.

## Why configure wildcard access URLs?

### Key benefits

- **Enables port access**:
  Each application gets a unique subdomain with [port support](../../workspaces/workspace-access/port-forwarding.md#dashboard) (for example, `8080--main--myworkspace--john.coder.example.com`).
- **Enhanced security**:
  Each application runs on its own subdomain, a separate browser origin, so malicious JavaScript in an application can't call the Coder API.
  Coder also limits which origins can send state-changing and WebSocket requests to non-public applications, as described in [Requests from other origins](./port-forwarding.md#requests-from-other-origins).
- **Better compatibility**:
  Most applications are designed to work at the root of a hostname rather than at a subpath, making subdomain access more reliable.

### Applications that require subdomain access

The following tools require wildcard access URL:

- **Vite dev server**:
  Hot module replacement and asset serving issues with path-based routing
- **React dev server**:
  Similar issues with hot reloading and absolute path references
- **Next.js development server**:
  Asset serving and routing conflicts with path-based access
- **JupyterLab**:
  More complex template configuration and security risks when using path-based routing
- **RStudio**:
  More complex template configuration and security risks when using path-based routing

## Configuration

`CODER_WILDCARD_ACCESS_URL` is necessary for [port forwarding](port-forwarding.md#dashboard) via the dashboard or running [coder_apps](../../templates/index.md) on an absolute path.
Set it to a wildcard hostname that resolves to Coder.
The value must contain exactly one `*` at the beginning of the hostname.
Coder replaces `*` with the generated application name, which stays within a single DNS label.

Coder supports the wildcard as a full label or with a suffix in the first label:

| Pattern              | Example generated application hostname           | Required DNS and TLS wildcard |
|----------------------|--------------------------------------------------|-------------------------------|
| `*.apps.example.com` | `8080--main--myworkspace--john.apps.example.com` | `*.apps.example.com`          |
| `*-apps.example.com` | `8080--main--myworkspace--john-apps.example.com` | `*.example.com`               |

For example, use the suffix pattern to keep the Coder dashboard and application hostnames at the same DNS level:

```dotenv
CODER_ACCESS_URL=https://apps.example.com
CODER_WILDCARD_ACCESS_URL=*-apps.example.com
```

This configuration serves the dashboard from `https://apps.example.com` and a workspace application from a hostname such as `https://8080--main--myworkspace--john-apps.example.com`.

### Sign-in hostname

Coder reserves the hostname that has `coder-signin` in place of `*` for app sign-in, such as `coder-signin.apps.example.com` for `*.apps.example.com` or `coder-signin-apps.example.com` for `*-apps.example.com`.
When a browser opens a subdomain app or port without an app session, Coder signs the browser in on the sign-in hostname and then redirects it to the app.
The sign-in hostname uses the same port as the app links in the dashboard.

The DNS and TLS wildcards for your wildcard access URL already cover the sign-in hostname.
If your load balancer, ingress, or firewall lists hostnames under the wildcard, add the sign-in hostname and route it to Coder with the original `Host` header.

The sign-in hostname sets the app session cookie on the wildcard's parent domain, without the port, so browsers send it to every hostname under that domain.
For `*.apps.example.com` that domain is `apps.example.com`, and for `*-apps.example.com` it's `example.com`.
The cookie holds an API key that can open the user's workspace apps, so with the suffix pattern, use a parent domain that only Coder serves, or a dedicated apps domain such as `*.apps.example.com`.
Browsers refuse the cookie when the parent domain is a single label, such as `localhost` for `*.localhost:3000` or `*-apps.localhost:3000`, and subdomain apps can't sign in.
For a local deployment, use a wildcard such as `*.apps.localhost:3000`.

### TLS Certificate Setup

Wildcard access URLs require a TLS certificate that covers the wildcard domain.
You have several options:

> [!TIP]
> You can use a single certificate for both the access URL and wildcard access URL.
> For `*.apps.example.com`, the certificate must include `apps.example.com` and `*.apps.example.com`.
> For `*-apps.example.com` with an access URL of `apps.example.com`, a certificate for `*.example.com` covers both hostnames.

#### Direct TLS Configuration

Configure Coder to handle TLS directly using the wildcard certificate:

```sh
export CODER_TLS_ENABLE=true
export CODER_TLS_CERT_FILE=/path/to/wildcard.crt
export CODER_TLS_KEY_FILE=/path/to/wildcard.key
```

See [TLS & Reverse Proxy](../setup/index.md#tls--reverse-proxy) for detailed configuration options.

#### Reverse Proxy with Let's Encrypt

Use a reverse proxy to handle TLS termination with automatic certificate management:

- [NGINX with Let's Encrypt](reverse-proxy-nginx.md)
- [Apache with Let's Encrypt](reverse-proxy-apache.md)
- [Caddy reverse proxy](reverse-proxy-caddy.md)

If your reverse proxy rewrites the request `Host` and forwards the original host in `X-Forwarded-Host`, configure [`CODER_PROXY_TRUSTED_ORIGINS`](../../reference/cli/server/index.md#--proxy-trusted-origins) to trust that proxy's address.
Otherwise Coder will ignore `X-Forwarded-Host` for subdomain app routing.

### DNS Setup

You'll need to configure DNS to point wildcard subdomains to your control plane:

> [!NOTE]
> We do not recommend using a top-level-domain for Coder wildcard access (for example `*.workspaces`), even on private networks with split-DNS.
> Some browsers consider these "public" domains and will refuse Coder's cookies, which are vital to the proper operation of this feature.

```txt
*.coder.example.com    A    <your-coder-server-ip>
```

Or alternatively, using a canonical name (CNAME) record:

```txt
*.coder.example.com    CNAME    coder.example.com
```

For a suffix pattern such as `*-apps.example.com`, DNS and TLS wildcards must cover the entire first label:

```txt
*.example.com    A    <your-coder-server-ip>
```

DNS providers and certificate authorities don't interpret `*-apps.example.com` as a wildcard record or certificate name.
Configure `*.example.com` instead, and make sure routing that wildcard to Coder doesn't conflict with other services under `example.com`.

### Workspace Proxies

If you're using [workspace proxies](workspace-proxies.md) for geo-distributed teams, each proxy requires its own wildcard access URL configuration:

```sh
# Main control plane
export CODER_WILDCARD_ACCESS_URL="*.coder.example.com"

# Sydney workspace proxy
export CODER_WILDCARD_ACCESS_URL="*.sydney.coder.example.com"

# London workspace proxy
export CODER_WILDCARD_ACCESS_URL="*.london.coder.example.com"
```

Each proxy's wildcard domain must have corresponding DNS records:

```txt
*.sydney.coder.example.com    A    <sydney-proxy-ip>
*.london.coder.example.com    A    <london-proxy-ip>
```

Each proxy serves its own [sign-in hostname](#sign-in-hostname) under its wildcard, such as `coder-signin.sydney.coder.example.com`.

### Apps in the dashboard

The right panel of the Agents page in [Coder Agents](../../coder-agents/index.md) shows workspace apps and port previews in a frame.
The browser loads a frame only if the Content Security Policy (CSP) of the dashboard page allows the origin of the app in its `frame-src` directive.
The `frame-src` directive of Coder's policy allows every host that serves workspace apps: the access URL, the wildcard access URL, and the URL and the wildcard access URL of each workspace proxy.

Browsers enforce every policy that a page gets, so a second policy can only remove access.
If a reverse proxy, load balancer, or ingress in front of Coder adds its own `Content-Security-Policy` header to dashboard pages, remove that header or change its `frame-src` directive.
That directive must allow `'self'`, the wildcard access URL, and the URL and the wildcard access URL of each workspace proxy, for example:

```txt
frame-src 'self' *.coder.example.com https://london.coder.example.com *.london.coder.example.com
```

If the header has a `child-src` or `default-src` directive but no `frame-src` directive, the browser applies that directive to frames, so add a `frame-src` directive.
If a URL uses a port other than the default port of its scheme, include the port (for example, `*.coder.example.com:8443`).
`CODER_ADDITIONAL_CSP_POLICY` doesn't change that header, because it changes only the policy that Coder sends.

If an app redirects to another origin in the frame (for example, an external sign-in page), every policy on the dashboard page must allow that origin, including a header that a reverse proxy adds.
To add the origin to the policy that Coder sends, set `CODER_ADDITIONAL_CSP_POLICY`:

```sh
export CODER_ADDITIONAL_CSP_POLICY="frame-src https://sso.example.com"
```

An app can't load in a frame if the app, or a proxy in front of the wildcard access URL, sends an `X-Frame-Options` header or a CSP `frame-ancestors` directive that doesn't allow the dashboard.

The browser keeps the policy that it got when the page loaded.
After you add a workspace proxy, users must reload the dashboard to load apps from that proxy.

When a policy on the dashboard page blocks the origin of the app, the right panel tells the user why and shows an **Open app in new tab** button.
In Firefox, the right panel shows an empty frame instead, because Firefox doesn't report enough about the block for the dashboard to identify the frame.
The block doesn't apply to a new tab, because `frame-src` applies only to frames.

## Template Configuration

In your Coder templates, enable subdomain applications using the `subdomain` parameter:

```tf
resource "coder_app" "code-server" {
  agent_id     = coder_agent.main.id
  slug         = "code-server"
  display_name = "VS Code"
  url          = "http://localhost:8080"
  icon         = "/icon/code.svg"
  subdomain    = true
  share        = "owner"
}
```

## Troubleshooting

### Applications not accessible

If workspace applications are not working:

1. Verify the `CODER_WILDCARD_ACCESS_URL` environment variable is configured correctly:
   - Check the deployment settings in the Coder dashboard (Settings > Deployment)
   - Make sure it matches your wildcard domain (for example, `*.coder.example.com`)
   - Restart the control plane if you made changes to the environment variable
2. Check DNS resolution for wildcard subdomains:

   ```sh
   dig test.coder.example.com
   nslookup test.coder.example.com
   ```

3. Make sure TLS certificates cover the wildcard domain
4. Confirm template `coder_app` resources have `subdomain = true`
5. If an app shows **This app sign-in is invalid, expired or already used** when you open a saved, shared, or restored sign-in link, open the app again from Coder.

   Each sign-in link works once and only for a short time.
   If the page appears on every sign-in, check that the clocks on your Coder servers and workspace proxies agree to within about 30&nbsp;seconds.
6. If the [sign-in hostname](#sign-in-hostname) shows the dashboard, a 404 page, a certificate error, or **Invalid Application URL**, check its routing.

   DNS, TLS, and your ingress must send it to the same Coder server or workspace proxy as your apps, with the original `Host` header.

## See also

- [Workspace Proxies](workspace-proxies.md) - Improve performance for geo-distributed teams using wildcard URLs
