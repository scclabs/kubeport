# KubePort Documentation

Documentation for the stateless `kp-apiserver` API gateway, `kpctl` CLI / MCP server, and `charts/kp-cluster` Helm chart:

- Architecture
  - [Overview](./architecture/overview.md)
  - [Subprojects & Open-Source Ecosystem](./architecture/ecosystem.md)
  - [Security & Authorization Model](./architecture/security-and-admission.md)
- Design
  - [API Server, Discovery, & Clients (`apiserver` & `cli`)](./design/apiserver-and-clients.md)
- Deployment & Integration
  - [Single-Cluster Deployment Guide](./deployment/standalone-and-demo.md)
  - [REST API Integration Reference (`/v1`)](./deployment/api-integration-reference.md)
- User Guide
  - [Quickstart (`kpctl` & MCP)](./user-guide/quickstart.md)
  - [Logs, Exec & Diagnostics](./user-guide/observability-and-diagnostics.md)
