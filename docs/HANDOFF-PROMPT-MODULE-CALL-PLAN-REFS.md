# Handoff: module-call plan refs are shipped; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-03, on `main`)

The plan overlay (`nimbus plan-view`, which ghosts pending Terraform
changes onto the graph) used to read references from
`configuration.root_module` only. A pending resource declared inside a
`module` block carried no references, so the network view put every module
subnet on the orphan strip and drew its module's VPC as an empty box.

Measured first with Terraform 1.16.4 and the aws provider 5.x:

- Changes are addressed absolutely, with instance keys
  (`module.app["a"].aws_subnet.s`, `module.net.module.sub.aws_subnet.nested`)
  and carry `module_address`; root changes have none.
- Inside a module, resource addresses and references are module-relative
  and keyless (`aws_subnet.a` referring to `aws_vpc.main.id`).
- A `var.X` is set at `module_calls.<name>.expressions.X`, relative to the
  caller; a module output is at `module.outputs.<out>.expression`, relative
  to the module; a reference into an instanced module keeps its key
  (`module.extra[0].subnet_id`).
- A `for_each` call has no `for_each_expression` field in that JSON; a
  `count` call has `count_expression`.

The rule, approved by Bryan (option A), in `internal/ui/planrefs.go`:

1. A resource reference is qualified by the change's module instance.
2. `var.X` is followed to the calling module's input expression and
   resolved in the caller.
3. `module.N[k].out` is followed into that module's output and resolved
   there.
4. Everything else (`each.*`, `count.*`, `local.*`, `data.*`, `path.*`,
   a bare `module.N`) yields nothing that matches.

An address is kept only if it is itself a pending change, exactly as
before. A counted referrer (`aws_subnet.x[0]`) finds its configuration with
the key stripped, which also helps the root module. No browser change was
needed: `plan.js` and `network.js` already match by full address. The
overlay is held in memory only, so there is no `--persist` case.

## Commits

- `8cfcba7` Tests: plan references made inside module calls, which nothing
  resolves yet (`internal/ui/plan_test.go`, `test/ui/network.test.js`,
  fixture `test/ui/testdata/terraform-plan-modules.json`, trimmed from a
  real `terraform show -json`)
- `5d211af` Plan overlay: resolve references made inside module calls
  (`internal/ui/plan.go`, new `internal/ui/planrefs.go`)
- `2b546e1` Docs: ROADMAP (residual gap moved into the Shipped plan-overlay
  entry), CHANGELOG Unreleased, one CLAUDE.md fact
- this handoff doc

CI: run 47263641634 on `2b546e1`, 30 of 30 jobs success.

## Proof

- Tests: `TestAPlanCarriesReferencesMadeInsideModuleCalls` and
  `TestUnfollowableModuleReferencesAreDropped` (Go), and "pending subnets
  inside module calls are drawn inside their pending network" (node; it
  passed before the fix too, as a guard on keyed addresses).
- Teeth-checks, each failing `TestAPlanCarriesReferencesMadeInsideModuleCalls`:
  ignore `module_calls`; qualify with the keyless config path; qualify as
  root; skip var resolution; qualify a nested module with its last segment
  only; do not strip a counted referrer's key. An explicit drop case for
  `each.`/`count.`/`local.`/`data.`/`path.`/`self` survived its injection
  (the pending filter already drops them), so it was removed and a comment
  says why.
- Checks: `gofmt -l .` empty, `go vet ./...` 0, `go test ./...` 0,
  `go test -race ./internal/...` 0, `node --test 'test/ui/*.test.js'`
  122/122.
- Real client: a scratch Nimbus (`--clouds aws --aws-port 4802
  --ui-port 4800`, scratch `--home` with the CA copied in), Terraform 1.16.4
  offline, config with root resources, `module.net` (VPC, subnet, nested
  `module.sub`), `module.app` for_each a/b and `module.extra` count=1.
  `terraform plan -out` exit 0, `terraform show -json` exit 0,
  `nimbus plan-view` exit 0. `/api/plan` now gives all five module subnets
  and `aws_subnet.root` the reference `module.net.aws_vpc.main`, and
  `aws_route_table.rt` references `module.app["a"].aws_subnet.s`,
  `module.extra[0].aws_subnet.s` and the VPC. Before the fix, every module
  resource carried none. In the browser's network view, all six subnets
  draw inside `module.net.aws_vpc.main`.

## Findings to report, not acted on

- `~/workspace/novabank-iac` has no module calls (one flat `main.tf`), so it
  is not an example of this gap, whatever earlier notes said.

## Out of scope (not built)

Locals (the plan JSON carries no locals expressions), data sources, any
other plan-overlay or Terraform surface, persisting the overlay.

## What remains (Intake)

- Wait for every asynchronous resource in an ARM deployment.
- Container app FQDN.

Do one item per session, only after Bryan approves a written plan. Rules:
lab credentials only (Azure tenant 00000000-0000-0000-0000-000000000001,
client 00000000-0000-0000-0000-000000000002, secret `nimbus`; AWS key and
secret `nimbus`); no network at runtime; scratch servers via `--home
<scratch>` after copying `nimbus-ca.pem` and `nimbus-ca-key.pem` from
`~/.nimbus/certs` into `<scratch>/certs`; Terraform offline via
`TF_CLI_CONFIG_FILE` pointing at an empty file and `terraform init
-plugin-dir=$HOME/.terraform.d/plugin-cache`; never stash, reset or switch
branches; macOS has no `timeout`, and zsh does not word-split `$var` or
accept unmatched globs (quote anything with `[`, `?` or `*`). If `gh run`
hangs or returns 502, `gh api "repos/Asere231/nimbus/actions/runs?head_sha=<sha>"`
works. When you finish, write your own handoff the same way:
self-contained, with commits, CI run id, proof, out of scope and what
remains, and no secrets.
