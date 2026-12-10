# Handoff — Azure subscription reads and management-group membership

Written 2026-12-10, at the end of the job that closed both of them. This
document assumes no context at all: everything needed to understand what
was done, what it cost, and what is still open is here.

## What the job was

Two items, both recorded as "Leaves out" lines on a shipped roadmap entry
("A limited service principal can `az login` under `--enforce-iam`",
2026-12-05). Neither appeared in the 2026-12-08 Intake measurement
report, so both had to be measured from scratch rather than cited.

1. **Reading ONE subscription was still decided by its own action**, so a
   principal whose only role is below the subscription — a resource
   group, a resource — was refused the very subscription that the listing
   had just shown it.
2. **Management-group membership was not modelled.** Management groups
   themselves worked (deployments at all four ARM scopes, `az account
   management-group create/list/show`), but nothing recorded which
   subscriptions belonged to a group, and an assignment at a group
   reached nothing below it.

Both are now built, tested, teeth-checked, proven with az 2.90.0, and
pushed. **Nothing from this job is outstanding.**

## Item 1 — the single subscription read

### What was measured, before any change

A scratch server with `--enforce-iam --principal`, a service principal
holding Reader at one resource group, driven through `az rest` so the
request is authenticated the way a real client's is:

```
az rest GET /subscriptions              -> lists 00000000-0000-0000-0000-000000000000
az rest GET /subscriptions/00000000-... -> ERROR: Forbidden
   (AuthorizationFailed) ... does not have authorization to perform action
   'Microsoft.Resources/subscriptions/read' over scope
   '/subscriptions/00000000-...'
GET /subscriptions/.../resourceGroups/team -> 200   (the control)
```

So the group-scoped role demonstrably worked at its own scope, and the
subscription above it was listed and not readable.

### The mechanism

`parseTarget` (`internal/azure/ids.go`) gives `t.Kind` the value
`"subscriptions"` for the collection and `"subscription"` for one. The
exemption in `authorize` (`internal/azure/authz.go`) that stopped the
LISTING being judged as a read at scope `/` keyed on the plural only, so
a single read fell through to `Microsoft.Resources/subscriptions/read` at
the subscription's own scope. A below-the-subscription assignment never
covers that scope, while `subscriptionVisible` deliberately accepts
exactly that case for the listing. The two paths disagreed by
construction.

### What settled the direction — the decisive finding

Not consistency for its own sake. **The listing already returns the whole
subscription object.** Read off that same measurement run:

```json
{
  "authorizationSource": "RoleBased",
  "displayName": "Nimbus Local",
  "id": "/subscriptions/00000000-0000-0000-0000-000000000000",
  "state": "Enabled",
  "subscriptionId": "00000000-0000-0000-0000-000000000000",
  "subscriptionPolicies": { "locationPlacementId": "...", "quotaId": "...", "spendingLimit": "Off" },
  "tenantId": "00000000-0000-0000-0000-000000000001"
}
```

Every byte the single read would give. So refusing the read protected
nothing; it only made two calls disagree about one subscription. The
general rule, now in CLAUDE.md: **when two calls disclose the same bytes,
the stricter one is not protecting anything — it is a divergence waiting
to be found.**

### What was built

One function decides both. The exemption in `authorize` now also covers
`t.Kind == "subscription"` for GET and HEAD, when
`subscriptionVisible(t.ID, s.assignmentScopes(p.ID))` — the same
predicate `listSubscriptions` uses. Three properties are deliberate and
each has a test:

- **It is a READ rule.** Only GET and HEAD take the path, so a write
  still goes through the action and a DELETE of a subscription is
  refused.
- **No assignment anywhere is still refused.** Such a caller is not
  visible to the predicate, so an empty listing and a refused read agree.
- **An assignment in another subscription reads neither.**

Tests are in `internal/azure/subscriptions_visible_test.go`, beside the
listing's own, with the measurement in the comment above them.

### Proven live, after the change

The group-only principal lists the subscription AND reads it through
`az rest` (`Nimbus Local | Enabled`), while `az rest --method delete` on
the same subscription is still `Forbidden`; and a principal with no
assignment anywhere gets `listing: []` and `403 AuthorizationFailed` on
the read.

### Teeth-checked

Three injections, each grep-verified in effect before the test ran:

1. the original plural-only exemption restored → the below-the-subscription
   read test fails naming the 403;
2. visibility ignored, so any caller reads any subscription → the no-role
   and other-subscription tests fail;
3. the method gate dropped → the delete test fails with 200 where it
   wants 403.

Commit `c4aa7fd`.

## Item 2 — management-group membership

### What was measured, before any change

The client call, exactly, from `az --debug`:

```
az account management-group subscription add -n platform -s {sub}
  -> PUT /providers/Microsoft.Management/managementGroups/platform
        /subscriptions/{sub}?api-version=2021-04-01       -> 404
  remove -> DELETE, the same path
```

The group's read answered `properties` of `displayName`,
`provisioningState` and `tenantId` — no `children`, no `details`. And as
a principal holding Reader AT the management group:

```
subscriptions listed:  []
GET the subscription:  403
GET a group inside it: 403
GET the mg itself:     200
```

So an assignment one scope above a subscription governed only the group
object. Membership is what gives that scope its meaning; without it the
scope is a container holding nothing.

### What was built

- **The membership path**, `mgSubscription`, a new target kind in
  `parseTarget`, routed in `arm.go` for PUT, DELETE and GET.
- **Storage**: a top-level `nimbusSubscriptions` field on the group's
  body, for the reason `nimbusContainer` and `nimbusSSHPort` are
  top-level — an extra field there is ignored by every client measured,
  where one invented under `properties` would sit among fields real ARM
  defines.
- **One parent.** Joining a group leaves whichever group held the
  subscription before. Without that it would be reachable from two groups
  at once and an assignment at either would govern it. The store is
  walked rather than a reverse index kept: a second place recording the
  same fact is the CloudWatch log-group index's bug waiting to happen,
  and there are a handful of groups at most. Writes go through
  `core.Store.Update`, so a second membership written at the same instant
  cannot restore the list this one read.
- **`children` only on `$expand=children`**, which is what real ARM gates
  it on. An always-present field is the "an empty object echoed back is
  not the same as absent" trap, and a client would flatten an empty list
  into configuration nobody wrote. The expand is read tolerantly, since
  a client may send `children,path`.
- **The reach.** `assignmentRule` gained `reaches []string`, filled in
  `rulesFor` from `s.subscriptionsUnder(scope)` — empty for every scope
  that is not exactly a management group — and `Applies` asks
  `a.covers(resource)` instead of `scopeCovers(a.scope, resource)`
  directly. `assignmentScopes` appends the same expansion, so visibility
  follows too. Both read the store per request, like the assignments
  themselves, so a subscription that joined or left seconds ago decides
  now.

**Groups stay FLAT**, which is the existing stated choice unchanged: one
level, each holding subscriptions. A nesting nothing consults would be a
claim the emulator cannot honour, and membership deciding authorization
needs none.

### The gap the routing opened, and closed

Routing a new target kind is a **refusal for everybody** until
`armAction` names it — "a gap that fails open is a permission nobody
granted" cuts the other way too, and it is easy to miss because the
feature itself works. Measured the moment the path existed: a DELETE
answered `403 ... Nimbus cannot yet work out which permission DELETE
/providers/... needs` to an Owner.

The three action strings are **verbatim** from Microsoft's RBAC reference
(`learn.microsoft.com/en-us/azure/role-based-access-control/permissions/
management-and-governance`, Microsoft.Management table, read 2026-12-10):

- `Microsoft.Management/managementGroups/subscriptions/read` — "Lists
  subscription under the given management group."
- `Microsoft.Management/managementGroups/subscriptions/write` —
  "Associates existing subscription with the management group."
- `Microsoft.Management/managementGroups/subscriptions/delete` —
  "De-associates subscription from the management group."

**The SCOPE is a stated divergence, and it errs toward allowing.**
Neither page gives a scope for these strings on their own. The
management-groups guide (`azure/governance/management-groups/manage`,
read the same day) says a MOVE needs permission "at each of the following
layers" and puts `Microsoft.management/managementgroups/subscriptions/
write` at the **child subscription**, with `.../managementgroups/write`
at **both** the target and the current parent group — three scopes for
one call, where `armAction` returns one. Nimbus checks the subscription,
the layer that page assigns to this exact string, and does not also
require write on either group. So something permitted here could be
refused by real Azure; that is the direction this emulator usually avoids
and there was no one-scope alternative, so it is stated rather than
hidden. It is narrow: the layers are only separable for a principal with
rights on the subscription and not on the group, and the guide adds that
the requirements "don't apply" when either group is the root.

Note the two pages spell the provider differently
(`Microsoft.management/managementgroups/...` in the guide,
`Microsoft.Management/managementGroups/...` in the reference). The
reference's casing is what a client sends.

### Proven live

Through az's own commands, against a running server:

- `az account management-group create --name platform` → 200;
- `az account management-group subscription add` → exit 0, the
  association body returned;
- `az account management-group show --name platform --expand` →
  `children: [('/subscriptions', '00000000-...')]`;
- `az account management-group subscription remove` → exit 0, and the
  expanded read then shows `children: []`.

And the reach, as a management-group Reader after a `--persist` restart:

- `subscriptions listed : ['00000000-...']`
- `read the subscription : Nimbus Local | Enabled`
- `read a group inside it: team`
- a write → `AuthorizationFailed`
- the membership DELETE → `AuthorizationFailed` naming
  `...managementGroups/subscriptions/delete` over the subscription's
  scope

then, once the membership is removed by a privileged principal:

- `listing: []`
- `read the subscription : 403`
- `read the group itself : 200` — still reachable, as it always was

### Teeth-checked

Seven injections in all, each grep-verified in effect before the test
ran, all failing by name:

1. the reach removed (the original bug);
2. membership not making a subscription visible;
3. joining a second group not leaving the first;
4. `children` present without the expand;
5. the remove a no-op;
6. the membership call unmapped again;
7. the write judged at the group instead of the subscription.

Commit `97351db`.

## Where the code is

- `internal/azure/authz.go` — the single-read exemption, `assignmentRule.
  reaches` and `covers`, `rulesFor` filling the reach, `assignmentScopes`
  expanding it, and the `mgSubscription` entry in `armAction`.
- `internal/azure/managementgroups.go` — membership storage, the PUT and
  DELETE handlers, `managementGroupMembers`, `subscriptionsUnder`,
  `managementGroupNameOf`, `expandManagementGroupChildren`,
  `expandsChildren`.
- `internal/azure/ids.go` — the `mgSubscription` target kind.
- `internal/azure/arm.go` — the route, and the `$expand=children` branch
  in `handleResource`'s GET.
- `internal/azure/subscriptions_visible_test.go` — item 1's tests.
- `internal/azure/managementgroups_members_test.go` — item 2's tests.

## State at the end

- Branch `main`, pushed, head `db435fc` (plus this handoff).
- **CI run `48640788265` on `db435fc`: success, 30 jobs, 0 non-success.**
  Its first attempt was `failure`, and the only non-success job was
  `test (macos-latest)` with `steps=0` — the runner never allocated, the
  documented non-failure — so it was rerun with `gh run rerun --failed`
  and came back green.
- Three commits: `c4aa7fd` (item 1), `97351db` (item 2), `db435fc`
  (docs).
- All five close-out checks pass locally: `gofmt -l .`, `go vet ./...`,
  `go test ./...`, `go test ./internal/core/` (the documentation guards),
  `node --test 'test/ui/*.test.js'` (122 pass, 0 fail).
- `docs/ROADMAP.md`: the `az login` entry now points at two new Shipped
  entries instead of listing the items as gaps; the head count moved from
  84 to 86; the deployments entry's "management groups are FLAT" claim
  keeps its wording, with a clause saying groups DO hold subscriptions
  now and that a group inside a group is what stays unmodelled.
- `docs/CHANGELOG.md`: a new section under Unreleased.
- `CLAUDE.md`: three new protocol facts in the Azure section.

## What is still open

Nothing from this job. Two things it deliberately did not do:

- **Nesting.** A management group inside a management group is still
  unmodelled, and that is the existing stated choice rather than an
  oversight.
- **The two group layers on a move.** Real Azure evaluates
  `.../managementgroups/write` at the target and the current parent group
  as well as the subscription; `armAction` returns one scope, so Nimbus
  checks the subscription alone. Changing this would need a
  multiple-resource shape in the Azure enforcement point, which AWS has
  and Azure does not.

## Working notes worth keeping

- **Quote every URL containing `?` in zsh.** An unquoted
  `curl .../metadata/endpoints?api-version=...` fails forty times over
  with `no matches found:` — the readiness loop prints that on every
  iteration and then says "up" anyway, because it exhausted rather than
  succeeded. The measurement still produced the right answer, so the
  failure was cosmetic and could just as easily have masked a server that
  was not running.
- **A scratch Nimbus home can reuse the trusted CA**: copy
  `nimbus-ca.pem` and `nimbus-ca-key.pem` into `<home>/certs/` and let
  the server certificate reissue. The combined `nimbus-ca-bundle.pem`
  that `REQUESTS_CA_BUNDLE` needs is written by `nimbus az register
  --run`, not by the server — a home without it fails every az command
  with `REQUESTS_CA_BUNDLE environment variable is specified with an
  invalid file path`, which reads as a certificate problem and is a
  missing file. Copying the bundle from another home works, since the CA
  is the same.
- **`az` needs a selected subscription even for management-group
  commands.** Without `az account set --subscription`, `az account
  management-group create` fails with `No subscription found. Run 'az
  account set' to select a subscription.` — which says nothing about
  management groups.
- **The `test (macos-latest)` job is sometimes `cancelled` with
  `steps=0`.** That is the hosted runner never being allocated, not a
  test failure: check the step count from `gh run view <id> --json jobs`
  before blaming a change. The commit immediately before this job's work
  (`e5282e6`, a docs-only handoff commit) failed exactly that way.
- **Read CI on the commit you pushed.** `gh run list --json headSha`
  rather than the newest run.

## The instruction this handoff carries forward

Same as the sessions before it:

- Measure before building, with the real client, and record what the
  measurement corrected — a brief's description of a finding is a
  starting point, not evidence. Both items here were exactly as reported,
  which is a result worth stating too; the valuable additions were the
  listing's body (which chose item 1's direction) and the unmapped-action
  gap (which the brief could not have known about, because it only exists
  once the route does).
- Present one plan with questions and wait for approval before editing.
- Test first, then teeth-check by injection — and **grep-verify the
  injection is in effect before running the test**. An injection that
  does not compile, or that does not match its own replacement pattern,
  reports a clean pass indistinguishable from a toothless test.
- Commit locally as you go; push once, at the end.
- Read CI on the pushed SHA, and run `go test ./internal/core/` before
  committing documentation — the documentation guards live there.
- Write only what was measured. A number in prose that nothing checks
  will drift; prefer a claim a test can hold.
