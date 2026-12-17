---
title: Define ImagePullSecrets for Coder workspaces
description: Create Kubernetes ImagePullSecrets so Coder workspaces can pull images from private registries.
---

Coder workspaces are commonly run as Kubernetes pods.
When run inside of an enterprise, the pod image is typically pulled from a private image registry.
This guide explains how to create an ImagePullSecret to use for authenticating to your registry, and how to define it in your workspace template.

## 1. Create Docker Config JSON File

Create a Docker configuration JSON file containing your registry credentials.
Replace `<your-registry>`, `<your-username>`, and `<your-password>` with your actual Docker registry URL, username, and password.

```json
{
    "auths": {
        "<your-registry>": {
            "username": "<your-username>",
            "password": "<your-password>"
        }
    }
}
```

## 2. Create Kubernetes Secret

Run the below `kubectl` command in the K8s cluster where you intend to run your Coder workspaces:

```console
kubectl create secret generic regcred \
  --from-file=.dockerconfigjson=<path-to-docker-config.json> \
  --type=kubernetes.io/dockerconfigjson \
  --namespace=<workspaces-namespace>
```

Inspect the secret to confirm its contents:

```console
kubectl get secret -n <workspaces-namespace> regcred --output="jsonpath={.data.\.dockerconfigjson}" | base64 --decode
```

The output should look similar to this:

```json
{
    "auths": {
        "your.private.registry.com": {
            "username": "ericpaulsen",
            "password": "xxxx",
            "auth": "c3R...zE2"
        }
    }
}
```

<a id="3-define-imagepullsecret-in-terraform-template"></a>

## 3. Use the secret in your template

Name the secret in the `image_pull_secrets` block of the workspace pod in your template, then push a new template version.
For an example, refer to [Pull images from a private registry](../../templates/managing-templates/image-management.md#pull-images-from-a-private-registry).
