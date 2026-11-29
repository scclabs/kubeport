# KubePort REST API Integration Reference (`/v1`)

All endpoints return JSON (except log streams and `/.well-known/jwks.json` / `/docs`) and authenticate via `Authorization: Bearer <token>`.

## Core & Discovery Endpoints

| Method | Path | Description |
| :--- | :--- | :--- |
| `GET` | `/healthz`, `/readyz`, `/version` | Liveness, readiness, and build version metadata |
| `GET` | `/.well-known/jwks.json` | Ed25519 public keys for offline STS JWT verification |
| `GET` | `/v1/kinds` | Core kinds + dynamically discovered CRDs |
| `GET` | `/v1/openapi.json` | Dynamically generated OpenAPI 3.1 specification |
| `GET` | `/v1/overview` | Cluster overview summary |
| `GET` | `/v1/namespaces/{namespace}/overview` | Namespace overview summary (`X-Kubeport-Namespace` supported) |
| `POST` | `/v1/sts/token` | Mint short-lived Ed25519 STS JWT for data-plane gateways |
| `GET`/`POST` | `/v1/auth/verify` | Edge forward-auth check for Ingress / Gateway API |

## Dynamic Resource & Action Endpoints

- **Canonical Namespaced CRUD**:
  - `GET`, `POST` `/v1/namespaces/{namespace}/{collection}`
  - `GET`, `PATCH`, `DELETE` `/v1/namespaces/{namespace}/{collection}/{name}`
  - `POST` `/v1/namespaces/{namespace}/{collection}/{name}:{suspend|unsuspend|scale}`
  - `GET` `/v1/namespaces/{namespace}/{collection}/{name}:logs`
  - `POST` `/v1/namespaces/{namespace}/{collection}/{name}:exec`
- **Server-Side Apply**:
  - `POST` `/v1/apply`, `POST` `/v1/namespaces/{namespace}/apply` (`application/yaml` or JSON, multi-doc supported)
- **Cluster-Scoped / Admin List**:
  - `GET`, `POST` `/v1/{collection}`, `GET`, `PATCH`, `DELETE` `/v1/{collection}/{name}`
- **Legacy Aliases**: 3+-segment `/v1/workspaces/{workspace}/*` paths alias transparently to `/v1/namespaces/{workspace}/*`.
