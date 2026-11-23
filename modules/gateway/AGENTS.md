# gateway module

**Owner scope:** SSH gateway. Terminates `ssh <devbox>` and routes it to the right devbox pod with the tenant's identity.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `gateway.scclabs.dev/v1alpha1`, kinds: SSHGateway, SSHRoute.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/gateway/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/gateway, apis/devbox; the tunnel or ingress in front of it

## Contract

- Owns `SSHGateway`, `SSHRoute`.
- Emits the SSH entry `Service` and its backing pod per gateway, and the
  resolved host/port an `SSHRoute` reports. `kpctl devbox forward` and the
  console's terminal both dial that status rather than a Service they compute.
- Routing is data, not code: adding a route is a CR, so the gateway holds no
  per-box configuration and a crash loses nothing.
- Reads outside its own kinds: the pods a route points at, and the Service it
  owns.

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
