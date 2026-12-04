# Make the Trusted Proxy Topology Explicit for Proxied Deployments

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the finding `zAeq` recorded in this plan's plan/findings.yaml. `AUTH_TRUSTED_PROXIES` defaults to empty, which trusts no proxy. On serverless and Kubernetes deployments behind a front-door proxy, every client then appears to come from the proxy address, so the per-client-IP limits act as process-wide buckets. This task makes the topology explicit: a startup warning, explicit manifest entries that the operator must fill in, and a documentation note in `.env.example`.

This task is security-relevant; security review is required.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. `config.Load` logs a startup warning (`slog.Warn`, following the existing SMTP warning) when `DEPLOY_MODE` is `serverless` or `k8s` and `AUTH_TRUSTED_PROXIES` is empty. The warning says that per-client-IP limits then key on the proxy address and act as process-wide buckets.
2. `deploy/cloudrun/service.yaml` and `deploy/k8s/base/configmap.yaml` each carry an explicit `AUTH_TRUSTED_PROXIES` entry with a comment naming the value the operator must supply: the front-door proxy or ingress-controller addresses or CIDRs. The shipped value must parse under `ParseTrustedProxies`: a commented-out key, or an empty value plus the comment, never an invalid placeholder.
3. The `.env.example` `AUTH_TRUSTED_PROXIES` comment states that behind a front proxy, an empty value makes the per-client-IP limits global.
4. Optional: log once per process the first time a request from an untrusted peer carries `X-Forwarded-For`.
5. Files likely touched: `api/internal/config/config.go`, `api/internal/config/config_test.go`, `deploy/cloudrun/service.yaml`, `deploy/k8s/base/configmap.yaml`, `.env.example`.

## Validation

1. Config unit tests cover the warning: emitted for `serverless` and `k8s` with an empty value, and absent for `local`, `container-host`, and a non-empty value. Capture it with a test `slog` handler.
2. A `kustomize build` of `deploy/k8s/base` (or a YAML parse of both manifests) succeeds, and the manifests' `AUTH_TRUSTED_PROXIES` value, if set, parses under `ParseTrustedProxies`.
3. `make build.api`, `make test` and `make lint` pass, and the config integration suite passes on an ephemeral `postgres:16` container with a unique name and its own port (never :5433).

## Metadata

tier: sonnet-med

## References

- Finding `zAeq` in this plan's plan/findings.yaml: `AUTH_TRUSTED_PROXIES` defaults to empty, so per-client-IP limits behind a front proxy key on the proxy address in serverless and k8s deployments, and the shipped manifests give no explicit topology.

## Status

Outcome: succeeded (2026-12-03). config.Load warns (slog.Warn) in serverless and k8s modes when AUTH_TRUSTED_PROXIES is empty; the test `TestLoad_TrustedProxiesWarning` covers it. The k8s configmap carries `AUTH_TRUSTED_PROXIES: ""` with a comment; the Cloud Run manifest carries a commented-out entry. The `.env.example` comment is updated. Validation: manifests parse, `make build.api`, `make test`, `make lint`, and the config integration suite on an ephemeral postgres:16 pass. Optional requirement 4 was not implemented.
Files: api/internal/config/config.go, api/internal/config/config_test.go, deploy/cloudrun/service.yaml, deploy/k8s/base/configmap.yaml, .env.example.
