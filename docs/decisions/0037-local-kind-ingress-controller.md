# ADR 0037: Local kind ingress controller

- Status: Accepted
- Date: 2026-12-28

## Context

Phase 17 needs HTTPS REST and WSS ingress for the local `kind` learning cluster. The previously common ingress-nginx project was archived on 2026-03-24, so starting a new local baseline on it would rely on an unmaintained controller. The `kind` cluster must expose its ingress only on loopback and should not require host networking or host ports in the workload pod.

## Decision

- Use the upstream Traefik Helm chart pinned to `43.4.0` (Traefik Proxy `3.8.3` as of 2026-12-28) in a dedicated `traefik` namespace.
- Use the standard Kubernetes `Ingress` API with a named Traefik `IngressClass`; route `/` to Public API and `/ws` to Realtime over the TLS `websecure` entrypoint.
- Expose Traefik through fixed NodePorts `30080` and `30443`; map them to host ports `8080` and `8443` on `127.0.0.1` using the kind node port mappings. Do not enable host networking or publish app/database/broker Services on the host.
- Generate a short-lived self-signed `localhost` certificate for this local exercise only. Keep the key out of the repository and remove its temporary file after creating the Kubernetes TLS Secret.
- Do not enable the Traefik dashboard or install optional CRD/Gateway providers for this baseline.

## Consequences

- Local REST and TLS WebSocket-upgrade traffic can use `https://localhost:8443` and `wss://localhost:8443/ws` without editing the Windows hosts file.
- The certificate is intentionally untrusted and must not be reused outside local development. The smoke check verifies the WSS route reaches Realtime, but the development chart does not provision JWT verification keys and therefore does not establish an authenticated WebSocket session.
- Traefik chart/controller version updates require reviewing the upstream chart release notes and revalidating the kind NodePort mappings.
- This decision does not establish a production ingress choice, public TLS strategy, or production secret-management workflow.

## References

- [Traefik Helm chart v43.4.0 release](https://github.com/traefik/traefik-helm-chart/releases/tag/v43.4.0)
- [Traefik Kubernetes quick start](https://doc.traefik.io/traefik/getting-started/kubernetes/)
- [Kubernetes ingress-nginx retirement notice](https://github.com/kubernetes/ingress-nginx)