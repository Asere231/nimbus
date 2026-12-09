# Handoff — the seven enforcement gaps, and what is left after them

Written 2026-12-09, on `main` at `37c5b6d`, pushed. Self-contained: it
assumes you know nothing about the session that produced it.

Nimbus is an offline, stdlib-only cloud emulator in Go (Azure, AWS and GCP
on one core, with a live visualizer). `CLAUDE.md` at the repo root is the
ground truth for how to work on it; `docs/ROADMAP.md` carries Shipped,
Known limits and Intake.

## What the job was

Seven Intake sub-items that shared one shape: something **stored or
accepted and then read by no decision**. That is the worst of the three
states a feature can be in, because the configuration says one thing, the
emulator does another, and nothing errors — so it looks like it works. All
seven are now closed, in three phases, test-first and teeth-checked, with
a real client driving each one.

## What was built

| Item | What it was | What it is now |
|---|---|---|
| 12.1 | A role's trust policy, unevaluated on plain `sts:AssumeRole` | Evaluated, gated on `--enforce-iam` |
| 12.2 | A Lambda's resource policy, stored and never read | Decides who may invoke, per qualifier |
| 7.1 | A token's OAuth scope, stored on the token and read by nothing | Decides, additively |
| 3.5 | A SAS's `srh`/`srq`, refused by name | Built; the four identity fields stay a Known limit |
| 6.4 | `x-goog-signedheaders` beyond `host` | Built |
| 5.2 | A Pub/Sub `deadLetterPolicy`, round-tripped and ignored | Decides when to give up |
| 11.6 | EKS access policies beyond four | AdminView and Hybrid transcribed; ClusterInsights a Known limit |

Commits `b5ef7e2`, `11a6f0c`, `8a502aa`, `fd2bc9b`, `bf048cc`, `ffc8416`,
`e0e60d2`, and the docs in `37c5b6d`. Each commit message carries its own
measurements; read those rather than re-deriving them.

## The findings worth carrying

**The report was wrong about three of the seven, and each correction
mattered.** 11.6's listing already worked — the measurement report had
probed a path that does not exist — so only the transcriptions were left.
6.4 was a confusing **refusal**, not a permissive gap: the signed-header
list was echoed into the canonical request while the header block was
always the single `host:` line, so a correctly signed URL could never
verify. And 3.5's layout was **wrong** rather than merely unenforced: the
query parameter carries the header NAMES while the signature covers
`name:value` lines read off the request, where Nimbus signed the
comma-joined name list. Measure before planning, and expect the plan to
move.

**One approved decision had to be deviated from, and saying so is the
point.** 12.1 was approved as an unconditional check, on my claim that
`authz.Evaluate` short-circuits on an unrestricted principal. That is only
true for an *unmapped* caller: `resolveCaller` does not consult
`EnforceIAM`, so an access key naming a role resolves to that role with
the flag off too, and `TestWithEnforcementOffNothingIsRefused` is a named
test for that contract. It is gated, the code says why, and the deviation
was reported rather than quietly made.

**12.2 could not have decided anything as scoped.** `AddPermission` stored
every principal under `"Service"`, so a document naming an IAM role
misstated the principal's kind and `rawPrincipal` treats a service
principal as a definite no against an IAM caller. Feeding the stored
policy into the evaluator would have been inert code — the exact pattern
this job existed to remove. The work stopped, the bug was reported with
the client call and the response, and the fix was approved before it was
made.

**An oracle beats documentation, twice over.** 3.5's layout was settled by
having azure-storage-blob 12.31.1 sign tokens offline from a
`UserDelegationKey` whose Value the test chose, and capturing the SDK's own
`string_to_sign` — which settled three things no page states: the `srh`
slot is its lines then a blank line while `srq` is a blank line then its
lines (so one of each makes 30 fields where an empty token has 28), and
the value is taken **verbatim**, which is the opposite of GOOG4. The same
technique settled 6.4 against a real `gcloud storage sign-url --headers`.

**Additive is what makes a scope gate honest.** Measured through a
recording listener, gcloud 592.0.0 asks for six scopes in one assertion,
four of them outside any table Nimbus could write. So the rule is "does
any scope permit this permission", not "is every scope known" — the second
would refuse gcloud's own token. An unknown scope grants nothing, which is
the refusing direction, and an empty set grants nothing, which is what a
real GCE instance with no scopes can do.

**Two injections survived the first teeth-check on 5.2, and both were
real.** Forwarding a dead-lettered message without acknowledging it broke
no assertion: the leftover is never delivered, so every end-to-end check
still passed, and it is forwarded again whenever its lease expires. Two
attempts at an end-to-end assertion could not see it either, because the
leftover's own lease suppresses the next pull — the test reads the backlog
directly now, because the claim is "the message leaves this subscription".
Separately, the nil-policy branch could be deleted with everything green,
because reading `maxDeliveryAttempts` out of a nil map yields zero and the
limit check already returns everything; it was deleted with the reasoning
in its place, and what it exposed was a missing **case** (a policy naming a
topic with no limit must not dead-letter on the first attempt), not a
missing guard.

**A refusal list rots as the code improves.** `srh`/`srq` moved out of
`TestUnsupportedUserDelegationFormsAreRefusedByName` into the test for what
works, and AdminView — which used to stand in there as the example of an
unevaluable EKS policy — was replaced by ClusterInsights, which genuinely
is one. Two tests that asserted "four" access policies now assert against
the table, because a count drifts the moment a policy is transcribed.

**One injection did not compile and therefore proved nothing.** It was
redone. `go test` runs vet, so a build failure looks like a pass if you
only read the exit line.

**Suspect the shell first.** zsh's globbing ate a URL containing `?` twice
in this session, and a `rm` glob that matched nothing silently aborted an
`&&` chain so that a `sed` never ran — which briefly looked like the google
provider dropping a scope. It was not.

## What is still open on these seven

Nothing, except two deliberate decisions, both now Known limits in
`docs/ROADMAP.md` with their reasoning so they are not re-litigated:

- **A user delegation SAS's `saoid`, `suoid`, `skdutid`, `sduoid`.** A SAS
  bearer presents no identity, so there is nobody to compare an object id
  against; Nimbus has no POSIX ACLs or directory identities; and nothing
  offline states the server-side check. They stay refused by name.
- **AmazonEKSClusterInsightsPolicy.** AWS publishes prose for it and no
  permission table, where the other six have one. It stays refused when it
  is associated.

Both are conditional: with a source, each is small.

## Where Intake stands

Known limits 29 → 31. The buildable total goes from about 20.25 – 32.75
sessions across 53 sub-items to about **17.25 – 29.5 across 46**. The
arithmetic was checked against
`~/workspace/nimbus-triage/intake-measurement-report.md` rather than
carried over: the seven were sized 0.25, 0.5, 0.5, 0.5 – 0.75, 0.25, 0.5
and 0.5, which is 3.0 – 3.25 between them, and it reconciles.

## Do not redo

- Any of the seven above. They are Shipped or Known limits.
- The seven Intake items closed by deciding on 2026-12-08 (HSM key types,
  P-256K, V2 signing, Azure's rotation minimums, the premium snapshot cap,
  the old service-SAS and user-delegation layouts).
- The post-quantum SSH key exchange (2026-12-08), the stray `NUL`-files
  fix (2026-12-08), and the IaC validation on Mac and Windows, which
  passed on both legs on 2026-12-08.
- Anything in the "do not redo" list of `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## Method, for whoever picks this up

- **Reading CI means reading the run on the commit you pushed.** A green
  run on an earlier commit says nothing about yours. Two jobs are known
  non-failures and are not regressions: `test (macos-latest)` sometimes
  reports `failure` with `steps=0`, which means the runner was never
  allocated and nothing ran (check the step count via
  `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`), and the
  `terraform azure-functions` job has a timer race where the container log
  shows `NIMBUS-TIMER-FIRED` while the step reports the host did not record
  it.
- Test first, then implement, then **inject the bug and watch the right
  test fail**. An injection that does not compile, or that a `-run` pattern
  does not select, proves nothing.
- Prove it with the real client — `aws`, `az`, `gcloud`, `terraform`, a
  real SDK — not only with Go tests. Several of this job's findings exist
  only because a real client was driven.
- `gofmt -l .`, `go vet ./...`, `go test ./...` and
  `node --test 'test/ui/*.test.js'` before finishing. `go test -race`
  cannot run on Windows without a C toolchain; CI's Linux leg is where it
  runs.
