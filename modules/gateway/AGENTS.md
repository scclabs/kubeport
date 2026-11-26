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

apis/gateway, apis/workspace (read only: `Workspace.spec.network` and `Workspace.spec.quota.maxDedicatedGateways`), apis/devbox, apis/infer (read/watch `InferService` canary/GAIE status only); Kubernetes `networking.k8s.io/v1/NetworkPolicy`; Kubernetes Gateway API `gateway.networking.k8s.io/v1/{Gateway,HTTPRoute}`; optional `cilium.io/v2/CiliumNetworkPolicy`; optional Envoy Gateway `gateway.envoyproxy.io/v1alpha1/{SecurityPolicy,ClientTrafficPolicy,BackendTrafficPolicy}`; optional Envoy AI Gateway `aigateway.envoyproxy.io/v1alpha1/{AIGatewayRoute,AIServiceBackend}`; optional GAIE `InferencePool` (`inference.networking.k8s.io/v1` | `inference.networking.x-k8s.io/v1alpha2`) (all detected via `RESTMapper`)

## Contract

- Owns `SSHGateway`, `SSHRoute`, `HTTPGateway`, `GatewayRoute`, `NetworkAccessPolicy`.
- Watches `InferService` for automatic Canary dual-Service weighted splitting (`{svc}-stable` / `{svc}-canary`) and optional GAIE `InferencePool` `backendRefs` when GAIE CRDs exist (gracefully falling back to standard `Service` otherwise).
- Supports explicit multi-`backends[]` (weighted split & HTTP header A/B matching), `mirror` (`RequestMirror` shadow traffic), and `trafficPolicy` (rate limit, circuit breaker, retry, LB algorithm, SSE long request timeout -> Envoy `BackendTrafficPolicy` + Gateway API `timeouts`).
- Supports **Shared** (multi-tenant cluster default, free) and **Dedicated** (single-workspace billable via `metering` `gateway-hour`, capped by `Workspace.spec.quota.maxDedicatedGateways`) tenancy modes for both `HTTPGateway` and `SSHGateway`.
- Emits per-gateway SSH entry `Service` (`externalTrafficPolicy: Local` by default; `LoadBalancerSourceRanges` automatically narrowed to workspace ingress allowlist on Dedicated gateways) and `acl.json` ConfigMap (consumed by `pkg/sshacl` with PROXY protocol v1/v2 & hot-reload support), plus per-gateway port allocation and effective client-IP ACLs on `SSHRoute`.
- Reconciles `HTTPGateway` (`Gateway` + optional Envoy `ClientTrafficPolicy` for `trustedProxyHops`/`proxyProtocol`) and workspace-scoped `GatewayRoute` (`kp-route-<name>` `HTTPRoute` + optional Envoy `SecurityPolicy` for client-IP CIDR ACLs, JWT, and extAuth) exclusively via Kubernetes Gateway API (Kubernetes `Ingress` is not supported). Dedicated `HTTPGateway` restricts `allowedRoutes` strictly to its owning workspace namespace.
- Compiles `Workspace.spec.network` (`egressMode: AllowAll|Allowlist|Blocklist|DenyAll`, `isolateCrossWorkspace` default `true`, `gatewayAccessMode: Shared|Dedicated`, ingress client-IP CIDRs) merged with active `NetworkAccessPolicy` CRs using a single-policy multi-target model:
  - L3/L4/L7 Pod plane: prefers `cilium.io/v2/CiliumNetworkPolicy` (default `AllowAll` with bidirectional cross-workspace `egressDeny` + cloud metadata `169.254.169.254/32` guard, native `toFQDNs` + DNS proxy on port 53, port-scoped `egressDeny`/`ingressDeny`, and `DenyAll` air-gapped egress), falling back to standard `NetworkPolicy` with honest degraded conditions.
  - Preserves intra-workspace pod traffic, CoreDNS, `kubeport-system` KubePort pods, and only authorized `HTTPGateway`/`SSHGateway` peers (Dedicated gateways are isolated to their owning workspace; workspaces in `gatewayAccessMode=Dedicated` exclude Shared gateways).
  - L7/L4 Gateway plane: projects `Workspace.spec.network` + `NetworkAccessPolicy` ingress CIDRs (intersected with route overrides) onto `GatewayRoute` (`HTTPRoute` + Envoy `SecurityPolicy`) and `SSHRoute`/`SSHGateway` (`acl.json` + Dedicated `LoadBalancerSourceRanges`).
- Routing is data, not code: adding a route is a CR, so the gateway holds no per-box configuration and a crash loses nothing.
- Reads outside its own kinds: `Workspace` (`spec.network` & `spec.quota`), the pods a route points at, the `Service`/`ConfigMap` it owns, and the `Gateway`, `HTTPRoute`, `SecurityPolicy`, `ClientTrafficPolicy`, `CiliumNetworkPolicy`, and `NetworkPolicy` objects it materializes.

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
