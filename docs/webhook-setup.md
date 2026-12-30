# Git Webhook Integration

Expo automatically disables experiments when their associated branches are deleted or merged using git webhooks.

## Supported Providers

- **GitHub** - push and pull request events
- **GitLab** - Push Hook and Merge Request Hook events
- **Gitea** - push, delete and pull request events

Each provider's own payload format is read. A branch deletion is recognized whichever way the
provider reports it: GitHub's `deleted` flag, the all-zero `after` commit that GitHub, GitLab and
Gitea send for a deleting push, or Gitea's separate `delete` event.

## How It Works

### Branch Deletion
When you delete a feature branch:
1. Git provider sends webhook event to controller
2. Controller finds all experiments matching that branch
3. Experiments are automatically disabled and cleaned up
4. No manual intervention needed

### Branch Merge
When a PR is merged:
1. Git provider sends a pull request event: GitHub and Gitea send action `closed` with
   `merged: true`, GitLab sends a Merge Request Hook with action `merge`
2. Controller checks experiments with `disableOnMerge: true`
3. Matching experiments are automatically disabled
4. Useful for cleaning up after feature completion

A pull request closed without merging disables nothing.

### Which Experiments an Event Reaches
An event reaches the experiments whose `branch` is the event's branch. Two optional fields narrow
that, so a branch of the same name in another repository does not disable an experiment:

- `repository` takes events only from that repository, given as `owner/name`. URLs such as
  `https://github.com/owner/name` and `git@github.com:owner/name.git` work too, and case is ignored.
  For GitLab the repository is the project's full path, such as `group/subgroup/project`.
- `gitProvider` takes events only from that provider's endpoint.

Set `repository` when one webhook secret serves several repositories, as with an organization
webhook.

The merge of a pull request from a fork stops nothing, since its branch is the fork's and not one of
this repository. An experiment that runs such a branch needs a `ttl`.

Expo learns of a merge or a deleted branch only from these events. One that is sent while no manager
replica runs, or before the experiment is created, is not made up for later. Set a `ttl` on every
experiment, so that it ends in any case, and redeliver the event from the Git provider if the
experiment should stop sooner.

## Setup

### Prerequisites

- Kubernetes controller deployed with the git webhook server enabled (see [Deployment](#deployment))
- An HTTPS endpoint, through an ingress or load balancer, that routes to the `git-webhook-service`
- One secret per git provider, used to verify each request

Each provider's requests are authenticated before anything else runs. If a provider has no secret
configured, every request from it is rejected with `401`.

## Deployment

The controller runs the git webhook server when it is started with `--git-webhook-addr`. The
default manifests in `config/` set it to `:8444`, and expose it through `git-webhook-service`
(port 80, targeting 8444) in the `expo-system` namespace. The flag is empty by default, so the
server is off unless it is set.

The server speaks plain HTTP. Put TLS in front of `git-webhook-service` with an ingress or load
balancer, and give the provider the `https://` URL of that endpoint.

Secrets are read from environment variables, which the default manifests fill from Secrets:

| Provider | Environment variable | Secret name (key `secret`) |
|----------|----------------------|----------------------------|
| GitHub   | `GITHUB_WEBHOOK_SECRET` | `github-webhook-secret` |
| GitLab   | `GITLAB_WEBHOOK_SECRET` | `gitlab-webhook-secret` |
| Gitea    | `GITEA_WEBHOOK_SECRET`  | `gitea-webhook-secret`  |

The secrets are optional references, so the pod starts without them. A provider without a secret
rejects all of its requests.

The secret is configured per controller, not per experiment. Each provider's secret must match the
value entered in that provider's webhook settings.

### GitHub Setup

1. **Create a webhook secret:**
   ```bash
   kubectl create secret generic github-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

2. **Configure webhook in GitHub:**
   - Go to Settings → Webhooks → Add webhook
   - Payload URL: `https://<controller-host>/webhook/github`
   - Content type: `application/json`
   - Secret: (paste the secret from step 1)
   - Events: Push and Pull requests (or Send me everything)
   - Active: ✓

3. **Controller Deployment:** the default manifests already set `GITHUB_WEBHOOK_SECRET` from the
   `github-webhook-secret` Secret. Create the Secret before the controller needs it, then restart
   the controller so it picks the secret up.

   GitHub signs each payload with HMAC-SHA256 in the `X-Hub-Signature-256` header. The controller
   verifies that signature.

### GitLab Setup

1. **Create a webhook secret:**
   ```bash
   kubectl create secret generic gitlab-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

2. **Configure webhook in GitLab:**
   - Go to Settings → Webhooks
   - URL: `https://<controller-host>/webhook/gitlab`
   - Secret token: (paste the secret from step 1)
   - Trigger: Push events, Merge request events
   - SSL verification: Enable

   GitLab sends the secret itself in the `X-Gitlab-Token` header, and the controller compares it
   with `GITLAB_WEBHOOK_SECRET`.

### Gitea Setup

1. **Create a webhook secret:**
   ```bash
   kubectl create secret generic gitea-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

2. **Create webhook in Gitea:**
   - Go to Repository → Settings → Webhooks
   - Target URL: `https://<controller-host>/webhook/gitea`
   - HTTP Method: POST
   - POST Content Type: application/json
   - Secret: (paste the secret from step 1)
   - Trigger on: Push events, Delete events, Pull Request events
   - Active: ✓

   Gitea signs each payload with HMAC-SHA256 in the `X-Gitea-Signature` header, and the controller
   verifies that signature. Gitea reports a deleted branch with a delete event, so enable delete
   events for branch deletion to disable experiments. Pull request events let merges disable
   experiments with `disableOnMerge`.

## Experiment Configuration

### Auto-disable on Branch Deletion

By default, all experiments are disabled when their branch is deleted:

```yaml
# checkout-v2.yaml
branch: feature/checkout-v2
# Disabled automatically when the branch is deleted (the default)
```

### Auto-disable on Merge

Optionally disable experiments when their PR is merged:

```yaml
# payment-retry.yaml
branch: feature/payment-retry
disableOnMerge: true   # Disabled when the branch's PR is merged
```

### Restarting an Experiment

A merge or a deletion stops the experiment through its status and leaves
`spec.enabled` alone, so applying the file again or a GitOps sync does not restart
it. To run it again:

```bash
expo enable <name> -n <namespace>
```

A later merge or deletion of the branch stops it again, and so does a delivery
that is sent again from the provider's page.

### Webhook Secrets

Secrets are not set on individual experiments. Each git provider has one secret for the whole
controller, configured as described in [Deployment](#deployment). The `gitProvider` field on an
experiment does not select a secret.

## Workflow Examples

### Safe Feature Testing with Auto-cleanup

```bash
# 1. Create feature branch and experiment
git checkout -b feature/checkout-v2
expo create feature/checkout-v2 --traffic none

# 2. Test the feature
# ... make changes, run tests ...

# 3. Merge to main (experiment auto-disables)
git push origin feature/checkout-v2
# ... create and merge PR ...

# 4. Experiment is automatically cleaned up
```

### Progressive Canary with Manual Disable

```bash
# 1. Create canary experiment
expo create feature/payment-v2 --traffic split --percent 5 --host payments.example.com

# 2. Test and monitor
# ... run monitoring ...

# 3. Option A: Increase traffic gradually
expo set-traffic experiment-dyn-payment-v2 --percent 20

# 4. Option B: Disable manually (or auto-on-merge)
expo disable experiment-dyn-payment-v2
```

### Multi-stage Rollout

```bash
# 1. Dev branch with isolated experiment
git checkout -b feature/db-opt
expo create feature/db-opt --traffic none

# 2. Merge to staging (experiment moves to staging cluster)
git push origin feature/db-opt
# ... PR review and merge ...

# 3. Test in staging (webhook disabled previous experiment)

# 4. Cherry-pick to production branch
git checkout -b feature/db-opt-prod
# ... manual testing ...
# Webhook auto-disables when branch is deleted
```

## Troubleshooting

### Webhook not triggering

1. **Check controller is running:**
   ```bash
   kubectl get pod -n expo-system -l app.kubernetes.io/name=expo-controller-manager
   ```

2. **Verify the webhook endpoint is reachable.** Forward the Service and send an unsigned request.
   It should return `401`, which shows the server is up and rejecting unauthenticated requests:
   ```bash
   kubectl port-forward -n expo-system svc/git-webhook-service 8444:80
   curl -i -X POST http://localhost:8444/webhook/github -d '{}'
   ```
   If the connection is refused, check that the controller was started with `--git-webhook-addr`.

3. **Check git provider webhook logs:**
   - GitHub: Settings → Webhooks → Recent Deliveries
   - GitLab: Settings → Webhooks → Edit → Recent events
   - Gitea: Repository → Settings → Webhooks → View latest

4. **Check the controller logs for the webhook server:**
   ```bash
   kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i webhook
   ```

### Webhook requests rejected with 401

The log line `Webhook secret not configured` means the provider's environment variable is empty.
Create the Secret and restart the controller. The line `Webhook authentication failed` means the
secret in the provider's settings does not match the Secret in the cluster.

1. **Verify secret matches:**
   ```bash
   kubectl get secret github-webhook-secret -n expo-system -o jsonpath='{.data.secret}' | base64 -d
   ```

2. **Regenerate if needed:**
   ```bash
   kubectl delete secret github-webhook-secret -n expo-system
   kubectl create secret generic github-webhook-secret \
     --from-literal=secret=$(openssl rand -hex 32) \
     -n expo-system
   ```

3. **Update git provider with new secret**

### Experiments not being disabled

1. **Check branch name matches:**
   ```bash
   kubectl get experiments -o jsonpath='{.items[*].spec.branch}'
   ```

2. **Verify webhook event was received:**
   ```bash
   kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep webhook
   ```

3. **Check RBAC permissions:**
   ```bash
   kubectl auth can-i update experiments --subresource=status --as=system:serviceaccount:expo-system:expo-controller-manager
   ```

## Security Considerations

### Signature Verification

Always configure a secret for every provider you use. Requests are rejected until a secret is set:

```bash
# Generate strong secret
openssl rand -hex 32

# Store securely, using the name the controller reads for that provider
kubectl create secret generic github-webhook-secret \
  --from-literal=secret=<generated-secret> \
  -n expo-system
```

### Network Security

1. **Use HTTPS only:**
   - Terminate TLS at the ingress or load balancer in front of `git-webhook-service`
   - Validate certificates in git provider

2. **IP Whitelisting:**
   - Restrict webhook endpoints to git provider IPs
   - Use NetworkPolicy in Kubernetes

3. **Request size:**
   - The server reads at most 25 MiB of a request body, GitHub's largest payload, and answers
     larger requests with 413 before checking their signature
   - The bodies of all requests together hold at most 96 MiB, and a request must arrive within 30
     seconds. While the total is used up, requests are answered with 503; redeliver them later

4. **Rate Limiting:**
   - Implement rate limiting on webhook endpoints
   - Prevent duplicate disable events

### Audit Trail

Track all webhook-triggered changes:

```bash
# View experiment status changes
kubectl get experiments -o jsonpath='{.items[*].status.message}'

# Check controller logs for webhook events
kubectl logs -n expo-system -l app.kubernetes.io/name=expo-controller-manager | grep -i webhook
```

## Best Practices

1. **Always use `disableOnMerge`** for important features
2. **Test webhook delivery** with git provider's test button
3. **Monitor experiment lifecycle** with status watches
4. **Review auto-disable patterns** periodically
5. **Keep webhook secrets rotated** (at least annually)
6. **Document branch naming conventions** for teams

## See Also

- [CLI Reference](cli.md) - Manual experiment management
- [API Reference](api.md) - Experiment specification
- [Examples](https://github.com/saleyn/expo/blob/main/examples/experiments/README.md) - Configuration examples
- [Troubleshooting](troubleshooting.md) - Common issues
