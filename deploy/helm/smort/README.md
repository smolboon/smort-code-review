# Smort Self-Hosted Helm Chart

Deploys the `smort-server` GitHub App webhook control plane on Kubernetes with non-root read-only containers and `/healthz` probes.

## Quick Install

```bash
kubectl create secret generic smort-secrets \
  --from-literal=SMORT_WEBHOOK_SECRET="$(openssl rand -hex 32)" \
  --from-literal=SMORT_GITHUB_DISPATCH_TOKEN="ghp_..."

helm upgrade --install smort ./deploy/helm/smort \
  --set existingSecret=smort-secrets \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=smort.internal.example.com
```
