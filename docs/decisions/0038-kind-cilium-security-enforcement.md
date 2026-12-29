# ADR 0038: Cilium enforcement for the local kind security baseline

- Status: Accepted for the local learning cluster only
- Date: 2026-12-29

## Context

Phase 18 requires Restricted Pod Security Admission, least-privilege workload identities, and NetworkPolicies whose enforcement is verified. The default kind network plugin does not enforce Kubernetes NetworkPolicies, and changing a live cluster's CNI would risk workload connectivity and persistent local state. The current backend needs narrowly scoped pod-to-pod access, DNS, and one fixed external market-provider destination from the Collector.

## Decision

- Create new local kind clusters with the default CNI and kube-proxy disabled, then install the pinned upstream Cilium Helm chart `1.20.5` with Kubernetes IPAM and kube-proxy replacement.
- Refuse to install over an existing cluster that still has kindnet; require the owner to recreate that local cluster instead of attempting an in-place CNI migration.
- Enforce Pod Security Admission `restricted` in `chirypto-app` and `chirypto-data`; use a dedicated ServiceAccount for every backend, stateful, migration, and bootstrap workload, with token mounting disabled and no workload RoleBindings or ClusterRoleBindings.
- Apply default-deny ingress and egress NetworkPolicies in both namespaces. Explicitly allow the ingress controller to API/Realtime, required internal gRPC and data-store paths, and DNS. Permit the Collector's external HTTPS only to `api.coinlore.net` through a Cilium FQDN policy.
- Add namespace ResourceQuota and LimitRange boundaries. Render PDBs only for workloads whose replica count exceeds `minAvailable`; do not install an HPA without a metrics source and measured scaling need.
- On service-context shutdown, close Realtime WebSockets with status `GoingAway` so clients can reconnect cleanly.
- Validate local enforcement with negative network probes, API-server rejection of a privileged pod, and impersonated RBAC checks for Secret reads and Pod creation.

## Consequences

- Local setup depends on Cilium chart availability and Cilium readiness before the application chart is installed. Cilium or policy readiness failures must fail the setup rather than silently fall back to a non-enforcing CNI.
- A pre-existing kindnet cluster must be deleted and recreated; `task k8s:delete` removes its local PVC data. `task k8s:down` retains Cilium and the cluster.
- The local image tag remains mutable. The chart accepts immutable image digests through `image.digests`, but registry scanning and release promotion are deferred to Phase 19.
- The local single-node cluster has no useful PDB for its singleton workloads and no metrics server for HPA. Production replica counts, PDBs, HPA signals, CNI, ingress, secret management, and deployment remain separate decisions and unverified.
- The network test proves this policy set on the local Cilium-backed kind cluster only; it is not evidence that a different CNI or hosted cluster enforces the same policy.

## References

- [Cilium installation using kind](https://docs.cilium.io/en/stable/installation/kind/)
- [Cilium installation using Helm](https://docs.cilium.io/en/stable/installation/k8s-install-helm/)
- [kind cluster configuration](https://kind.sigs.k8s.io/docs/user/configuration/)
- [Kubernetes Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/)
- [Kubernetes NetworkPolicies](https://kubernetes.io/docs/concepts/services-networking/network-policies/)