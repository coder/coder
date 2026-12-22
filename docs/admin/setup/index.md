---
title: Configure control plane access
description: Configure your Coder control plane with server settings and environment variables.
icon_path: ./images/icons/toggle_on.svg
---

You configure the control plane primarily with environment variables.
This page covers access URLs, listen addresses, TLS, the database, and outbound proxies.
To look up any other setting by its environment variable, CLI flag, or YAML key, refer to the [configuration reference](./configuration-reference.md).
You can also run `coder server --help` or read the [`coder server` CLI reference](../../reference/cli/server/index.md).

## Access URL

`CODER_ACCESS_URL` is required if you are not using the tunnel.
Set this to the external URL that users and workspaces use to connect to Coder (for example, <https://coder.example.com>).
This should not be localhost.

Access URL should be an external IP address or domain with DNS records pointing to Coder.

### Tunnel

If an access URL is not specified, Coder will create a publicly accessible URL to reverse proxy your deployment for simple setup.

## Address

You can change which port(s) Coder listens on.

```sh
# Listen on port 80
export CODER_HTTP_ADDRESS=0.0.0.0:80

# Enable TLS and listen on port 443)
export CODER_TLS_ENABLE=true
export CODER_TLS_ADDRESS=0.0.0.0:443

## Redirect from HTTP to HTTPS
export CODER_REDIRECT_TO_ACCESS_URL=true

# Start the control plane
coder server
```

## Wildcard access URL

> [!TIP]
> Learn more about the [importance and benefits of wildcard access URLs](../networking/wildcard-access-url.md)

`CODER_WILDCARD_ACCESS_URL` is necessary for [port forwarding](../networking/port-forwarding.md#dashboard) via the dashboard or running [coder_apps](../../templates/index.md) on an absolute path.
Set it to a wildcard hostname that resolves to Coder, such as `*.coder.example.com` or `*-coder.example.com`.
The suffix form creates application hostnames such as `8080--main--myworkspace--john-coder.example.com`.
It requires a DNS record and TLS certificate for `*.example.com`.

> [!NOTE]
> We do not recommend using a top-level-domain for Coder wildcard access (for example `*.workspaces`), even on private networks with split-DNS.
> Some browsers consider these "public" domains and will refuse Coder's cookies, which are vital to the proper operation of this feature.

If you are providing TLS certificates directly to the control plane, either

1. Use a single certificate and key for both the root and wildcard domains.
1. Configure multiple certificates and keys via [`coder.tls.secretNames`](../../../helm/coder/values.yaml) in the Helm Chart, or [`--tls-cert-file`](../../reference/cli/server/index.md#--tls-cert-file) and [`--tls-key-file`](../../reference/cli/server/index.md#--tls-key-file) command line options.

   These options both take a comma separated list of files.
   List certificates and their respective keys in the same order.

After you enable the wildcard access URL, you should [disable path-based apps](../security/security-best-practices.md#disable-path-based-apps) for security.

## TLS & Reverse Proxy

The control plane can directly use TLS certificates with `CODER_TLS_ENABLE` and accompanying configuration flags.
However, Coder can also run behind a reverse-proxy to terminate TLS certificates from LetsEncrypt.

- [Apache](../networking/reverse-proxy-apache.md)
- [Caddy](../networking/reverse-proxy-caddy.md)
- [NGINX](../networking/reverse-proxy-nginx.md)

### Kubernetes TLS configuration

Below are the steps to configure Coder to terminate TLS when running on Kubernetes.
You must have the certificate `.key` and `.crt` files in your working directory prior to step 1.

1. Create the TLS secret in your Kubernetes cluster

   ```sh
   kubectl create secret tls coder-tls -n <coder-namespace> --key="tls.key" --cert="tls.crt"
   ```

   You can use a single certificate for the both the access URL and wildcard access URL.
   The certificate Common Name (CN) must match the wildcard domain, such as `*.example.coder.com`.

1. Reference the TLS secret in your Coder Helm chart values

   ```yaml
   coder:
     tls:
       secretNames:
         - coder-tls

     # Alternatively, if you use an Ingress controller to terminate TLS,
     # set the following values:
     ingress:
       enable: true
       tls:
         enable: true
         secretName: coder-tls
         wildcardSecretName: coder-tls
   ```

## PostgreSQL Database

Coder uses a PostgreSQL database to store users, workspace metadata, and other deployment information.
Use `CODER_PG_CONNECTION_URL` to set the database that Coder connects to.
If unset, PostgreSQL binaries will be downloaded from Maven (<https://repo1.maven.org/maven2>) and store all data in the config root.
With `CODER_PG_CONNECTION_URL` unset, Coder selects the built-in database using the directories in the config root:

| `postgres/data`                                   | `postgres/data-v2`                                | Coder startup                                         |
|---------------------------------------------------|---------------------------------------------------|-------------------------------------------------------|
| Missing                                           | Missing                                           | Initializes PostgreSQL 18 in `postgres/data-v2`.      |
| `PG_VERSION` is `13`                              | Missing                                           | Opens the existing PostgreSQL 13 database.            |
| Missing                                           | `PG_VERSION` is `18`                              | Opens the existing PostgreSQL 18 database.            |
| Present                                           | Present                                           | Refuses to start without changing either directory.   |
| Missing `PG_VERSION` or any value other than `13` | Missing                                           | Refuses to start without changing `postgres/data`.    |
| Missing                                           | Missing `PG_VERSION` or any value other than `18` | Refuses to start without changing `postgres/data-v2`. |

Coder also refuses to start if it cannot inspect either directory.
Updating Coder does not upgrade an existing built-in PostgreSQL 13 database to 18.

> [!NOTE]
> PostgreSQL 13 is the minimum supported version for external databases.

To move an existing database off PostgreSQL 13, follow [Migrate from the built-in database to an external database](#migrate-from-the-built-in-database-to-an-external-database).

> [!WARNING]
> Older Coder releases cannot open `postgres/data-v2`.
> If you downgrade, an older release can start a separate, empty PostgreSQL 13 database in `postgres/data` instead of using your PostgreSQL 18 data.
> Back up the built-in database before downgrading.
> If both directories exist when you return to this release, Coder refuses to start until you back up both and move aside the directory you do not intend to use.

If you are using the built-in PostgreSQL deployment and need to use `psql` (aka the PostgreSQL interactive terminal), output the connection URL with the following command:

```console
$ coder server postgres-builtin-url
psql "postgres://coder@localhost:49627/coder?sslmode=disable&password=feU...yI1"
```

<a id="migrating-from-the-built-in-database-to-an-external-database"></a>

### Migrate from the built-in database to an external database

If your built-in database uses PostgreSQL 18 (`postgres/data-v2`), choose an external database that runs PostgreSQL 18 or later.
Use `pg_dump` and `psql` from the same major version as the external database.
[`pg_dump`](https://www.postgresql.org/docs/18/app-pgdump.html) can't dump a database that runs a newer major version of PostgreSQL.

1. Stop your Coder deployment.
1. Run `coder server postgres-builtin-serve` in a background terminal.
1. Run `coder server postgres-builtin-url` and copy its output command.
1. Run `pg_dump <built-in-connection-string> > coder.sql` to dump the internal database to a file.
1. Restore that content to an external database with `psql <external-connection-string> < coder.sql`.
1. Start your Coder deployment with `CODER_PG_CONNECTION_URL=<external-connection-string>`.

<a id="configuring-coder-behind-a-proxy"></a>

## Configure Coder behind a proxy

To configure Coder behind a corporate proxy, set the environment variables `HTTP_PROXY` and `HTTPS_PROXY`.
Be sure to restart the control plane.
Lowercase values (for example, `http_proxy`) are also respected in this case.

## Continue your setup with external authentication

Coder supports external authentication via OAuth2.0.
This allows enabling integrations with Git providers, such as GitHub, GitLab, and Bitbucket.

External authentication can also be used to integrate with external services like JFrog Artifactory and others.

Refer to the [external authentication](../external-auth.md) section for more information.

## Next steps

- [Set up and manage templates](../../templates/index.md)
- [Set up external provisioners](../../install/operate/provisioners/index.md)
