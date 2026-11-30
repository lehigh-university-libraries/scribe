# Scribe Terraform

Terraform owns GCP inference, deployment identities, Secret Manager, and the
cloud application/data resources retained during cutover. The on-prem runtime
is the base Docker Compose file; Terraform exports its non-secret environment
and dedicated VM credential. Foundation owns shared project APIs and registry
resources.

Follow the [deployment guide](../docs/operations/deployment.md) for workspace
applies, VM preparation, cutover, key rotation, and retained cloud resources.
Run `make terraform-check` for validation and mocked cutover plans.
