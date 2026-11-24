# gateway module

**Owner scope:** SSH gateway, L7 Ingress / Gateway API management, and workspace network access policies. Terminates `ssh <devbox>` and routes it to the right devbox pod with the tenant's identity, reconciles `HTTPGateway` and `IngressRoute` onto Kubernetes `Ingress` or `gateway.networking.k8s.io/v1` `Gateway`/`HTTPRoute`, and compiles per-workspace `NetworkAccessPolicy` allowlists/blocklists into Kubernetes `NetworkPolicy` objects.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `gateway.scclabs.dev/v1alpha1`, kinds: SSHGateway, SSHRoute, HTTPGateway, IngressRoute, NetworkAccessPolicy.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/gateway/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/gateway, apis/devbox; Kubernetes `networking.k8s.io/{Ingress,NetworkPolicy}`; optional Gateway API `gateway.networking.k8s.io/v1/{Gateway,HTTPRoute}`; the tunnel or ingress in front of it

## Contract

- Owns `SSHGateway`, `SSHRoute`, `HTTPGateway`, `IngressRoute`, `NetworkAccessPolicy`.
- Emits the SSH entry `Service` and its backing pod per gateway, and the
  resolved host/port an `SSHRoute` reports. `kpctl devbox forward` and the
  console's terminal both dial that status rather than a Service they compute.
- Reconciles `HTTPGateway` (`Ingress` or `GatewayAPI` driver) and workspace-scoped
  `IngressRoute` (`kp-route-<name>` `Ingress` or `HTTPRoute`), detecting Gateway API
  CRDs via `RESTMapper` so clusters without Gateway API CRDs report `Pending` cleanly.
- Compiles all active `NetworkAccessPolicy` objects in a workspace namespace into
  at most two workspace `NetworkPolicy` objects (`kp-ws-netacl-egress`,
  `kp-ws-netacl-ingress`) with deny-overrides-allow semantics, preserving
  intra-workspace pod traffic, CoreDNS, and `kubeport-system` control-plane traffic,
  while excluding sandbox pods (`kubeport.scclabs.dev/workload-kind=sandbox`) on egress.
- Routing is data, not code: adding a route is a CR, so the gateway holds no
  per-box configuration and a crash loses nothing.
- Reads outside its own kinds: the pods a route points at, the Service it owns,
  and the `Ingress`, `Gateway`, `HTTPRoute`, and `NetworkPolicy` objects it materializes.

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
