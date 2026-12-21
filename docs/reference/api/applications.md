# Applications

## Sign in to workspace apps

### Code samples

```shell
# Example request using curl
curl -X GET http://coder-server:8080/api/v2/applications/auth-redirect \
  -H 'Coder-Session-Token: API_KEY'
```

`GET /api/v2/applications/auth-redirect`

Signs workspace apps in to your account with a new API key, then sends you on to `redirect_uri`.
For subdomain apps, it redirects to a sign-in host under the same wildcard app hostname, which sets the app session cookie and then redirects to `redirect_uri`. For path apps on a workspace proxy, it redirects to the proxy access URL with the path and query of `redirect_uri` and the encrypted API key added to the query.
The key can only connect to workspace apps, and it expires when your session does or after the default session duration, whichever comes first.
Redirects you to the login page when you aren't signed in.

### Parameters

| Name           | In    | Type   | Required | Description                                                                                                                                                                                                                                          |
|----------------|-------|--------|----------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `redirect_uri` | query | string | false    | URL to redirect to. The route returns `400` without it, and the URL must be the primary wildcard app hostname, a workspace proxy access URL, or a workspace proxy wildcard app hostname, and must not be a reserved hostname such as `coder-signin`. |

### Responses

| Status | Meaning                                                        | Description | Schema |
|--------|----------------------------------------------------------------|-------------|--------|
| 303    | [See Other](https://tools.ietf.org/html/rfc7231#section-6.4.4) | See Other   |        |

To perform this operation, you must be authenticated. [Learn more](authentication.md).

## Get applications host

### Code samples

```shell
# Example request using curl
curl -X GET http://coder-server:8080/api/v2/applications/host \
  -H 'Accept: application/json' \
  -H 'Coder-Session-Token: API_KEY'
```

`GET /api/v2/applications/host`

### Example responses

> 200 Response

```json
{
  "host": "string"
}
```

### Responses

| Status | Meaning                                                 | Description | Schema                                                         |
|--------|---------------------------------------------------------|-------------|----------------------------------------------------------------|
| 200    | [OK](https://tools.ietf.org/html/rfc7231#section-6.3.1) | OK          | [codersdk.AppHostResponse](schemas.md#codersdkapphostresponse) |

To perform this operation, you must be authenticated. [Learn more](authentication.md).
