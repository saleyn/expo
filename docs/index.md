# Expo

Expo is a Kubernetes controller that runs a feature branch as an `Experiment`
resource next to production, and routes traffic to it in one of three modes:

- **`none`**: the experiment runs isolated, with no user traffic.
- **`split`**: a manual canary, weighted by `trafficPercent` through an Ingress.
- **`all`**: the experiment's pods join the production Service pool, so they
  take a share set by the replica counts.

Start with the [quick start](quickstart.md), then see the [API reference](api.md)
for every field and status value.

The source, issues and releases are on
[GitHub](https://github.com/saleyn/expo).
