# Milestone prompts

One prompt per milestone, up to M28 (M27 has none). Later work arrived as
pasted briefs, and each of those jobs ends in a `docs/HANDOFF-PROMPT-*.md`. Start each Claude Code session from the `nimbus` folder with:

```
Work on docs/prompts/<file>. Start in plan mode: read the prompt, CLAUDE.md and
docs/ROADMAP.md, inspect the relevant code, and show me your plan before editing.
```

Do them in order. Each one ends at a clean commit with the milestone marked done in `docs/ROADMAP.md`.

| File | Milestone | Needs on your machine |
|---|---|---|
| `m01-finish-azure-core.md` | Finish M1: prove Terraform, harden, CI | Go, Terraform |
| `m02-storage.md` | Storage data plane (Blob, Queue, Table) | + Azure CLI |
| `m03-aks.md` | AKS on k3s | + Docker, kubectl |
| `m04-identity-secrets-acr.md` | Key Vault, managed identities, ACR | + Docker |
| `m05-breadth.md` | API-spec coverage, ARM/Bicep deployments, `az` CLI | + Bicep CLI |
| `m06-visualizer-v2.md` | Timeline, diff, Kubernetes view, export | Browser |
| `m07-aws-core.md` | AWS: IAM, S3, VPC | + AWS CLI |
| `m08-aws-compute.md` | EKS, Lambda, DynamoDB | + Docker |
| `m09-gcp-core.md` | GCP: projects, networks, Cloud Storage | + gcloud CLI |
| `m10-gcp-compute.md` | GKE, Pub/Sub, Cloud Run | + Docker |
| `m11-compute-instances.md` | Instances on all three clouds, on a new `vm` engine | + Docker, ssh |
| `m12-correctness-pass.md` | Four defects that mislead rather than merely lack | + Docker, AWS CLI |
| `m13-authorization-core.md` | Authorization that can say no: the engine, and AWS IAM | Terraform |
| `m14-rbac-and-explain.md` | Azure RBAC, GCP IAM, and showing why | Browser |
| `m15-azure-complete.md` | Finishing Azure: Container Apps that run, Log Analytics that holds logs | + Docker, Azure CLI (`log-analytics` extension) |
| `m16-vpc-view.md` | A network view for AWS and GCP | Browser |
| `m17-resource-policies.md` | Policies attached to the resource, not the caller | Terraform |
| `m18-windows.md` | Windows, properly | A Windows machine |
| `m19-restart-survival.md` | Surviving a restart | + Docker, Terraform |
| `m20-functions.md` | Azure Functions, and a look at Cloud Functions | + Docker |
| `m21-cross-platform.md` | Prove it on macOS and Linux | A Mac |
| `m22-storage-sas.md` | A SAS that actually decides | Azure CLI, Terraform |
| `m23-keyvault-keys-certs.md` | Key Vault keys and certificates | Azure CLI, Terraform |
| `m24-gcp-functions.md` | GCP Cloud Functions | + Docker, gcloud CLI |
| `m25-eks-irsa.md` | EKS OIDC and IRSA | + Docker, AWS CLI, kubectl |
| `m26-gcp-oauth.md` | GCP OAuth and token exchange | gcloud CLI, Terraform |
| `m28-enterprise-offline-contract.md` | The enterprise offline contract; `m28-triage-report.md` is its triage | + Docker |

## If a session goes off track

- **It starts the next milestone:** "Stop. Only the done-criteria in the prompt. Note the rest under Later in ROADMAP.md."
- **It guesses a protocol detail:** "Show me where the client does that: the SDK source or a debug log line."
- **It gets stuck in a loop on one error:** "Stop. Summarise what you tried, what the client sent, and what we returned. Then propose two different approaches."
- **The session is long:** "Get to a green commit, write what's left at the top of ROADMAP.md, and stop."
