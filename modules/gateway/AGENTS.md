# gateway module

**Owner scope:** SSH gateway, L7 Gateway API management, and workspace network access policies. Terminates `ssh <devbox>` and routes it to the right devbox pod with the tenant's identity (preserving client source IPs and enforcing ACLs), reconciles `HTTPGateway` and `GatewayRoute` exclusively onto Kubernetes Gateway API (`gateway.networking.k8s.io/v1` `Gateway`/`HTTPRoute`) plus optional Envoy Gateway `SecurityPolicy` (`gateway.envoyproxy.io/v1alpha1`), and compiles per-workspace `NetworkAccessPolicy` allowlists/blocklists into Cilium `CiliumNetworkPolicy` (preferred when installed) or standard Kubernetes `NetworkPolicy` objects plus gateway client-IP projections.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `gateway.scclabs.dev/v1alpha1`, kinds: SSHGateway, SSHRoute, HTTPGateway, GatewayRoute, NetworkAccessPolicy.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/gateway/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/gateway, apis/devbox; Kubernetes `networking.k8s.io/v1/NetworkPolicy`; Kubernetes Gateway API `gateway.networking.k8s.io/v1/{Gateway,HTTPRoute}`; optional `cilium.io/v2/CiliumNetworkPolicy`; optional Envoy Gateway `gateway.envoyproxy.io/v1alpha1/SecurityPolicy` (all detected via `RESTMapper`)

## Contract

- Owns `SSHGateway`, `SSHRoute`, `HTTPGateway`, `GatewayRoute`, `NetworkAccessPolicy`.
- Emits the SSH entry `Service` (`externalTrafficPolicy: Local` by default + optional `loadBalancerSourceRanges`) and `kp-ssh-gateway-acl` ConfigMap (`acl.json`), plus the resolved host/port and effective client-IP ACLs an `SSHRoute` reports. `kpctl devbox forward` and the console's terminal both dial that status rather than a Service they compute.
- Reconciles `HTTPGateway` and workspace-scoped `GatewayRoute` (`kp-route-<name>` `HTTPRoute` + optional Envoy Gateway `SecurityPolicy` for client-IP CIDR ACLs, JWT, and extAuth) exclusively via Kubernetes Gateway API (Kubernetes `Ingress` is not supported), detecting Gateway API and Envoy Gateway CRDs via `RESTMapper` so clusters without them report `Pending`/degraded cleanly.
- Compiles all active `NetworkAccessPolicy` objects in a workspace namespace using a single-policy multi-target model:
  - L3/L4/L7 Pod plane: prefers `cilium.io/v2/CiliumNetworkPolicy` (with native `toFQDNs` + DNS proxy on port 53, port-scoped `egressDeny`/`ingressDeny`, and cloud metadata `169.254.169.254/32` guard) when Cilium CRDs are installed, falling back to at most two standard `NetworkPolicy` objects (`kp-ws-netacl-egress`, `kp-ws-netacl-ingress`) with honest degraded conditions (`PortBlocklistRequiresCilium`, `DomainsRequireCilium`, `PartiallyEnforced`).
  - Preserves intra-workspace pod traffic, CoreDNS, `kubeport-system`, and all registered `HTTPGateway`/`SSHGateway` data-plane peers on ingress; excludes sandbox pods (`kubeport.scclabs.dev/workload-kind=sandbox`) on egress.
  - L7/L4 Gateway plane: projects workspace `Ingress`/`Both` CIDRs (with `scope: All|Gateway`, intersected with route-level `allowedCIDRs`/`deniedCIDRs`) onto `GatewayRoute` (`HTTPRoute` + Envoy `SecurityPolicy`) and `SSHRoute`/`SSHGateway` (`kp-ssh-gateway-acl`).
- Routing is data, not code: adding a route is a CR, so the gateway holds no per-box configuration and a crash loses nothing.
- Reads outside its own kinds: the pods a route points at, the `Service`/`ConfigMap` it owns, and the `Gateway`, `HTTPRoute`, `SecurityPolicy`, `CiliumNetworkPolicy`, and `NetworkPolicy` objects it materializes.

## Tests

- Unit tests next to the code: `go test ./modules/gateway/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/gateway/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/gateway/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
