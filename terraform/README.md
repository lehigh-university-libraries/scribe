# Scribe Terraform

Terraform owns GCP inference, deployment identities, Secret Manager, and the
retained cloud storage resources. The on-prem runtime
is the base Docker Compose file; Terraform exports its non-secret environment
and dedicated VM credential. Foundation owns shared project APIs and registry
resources.

Follow the [deployment guide](../docs/operations/deployment.md) for workspace
applies, VM releases, key rotation, and runtime configuration.
Run `make terraform-check` for validation and mocked runtime plans.
