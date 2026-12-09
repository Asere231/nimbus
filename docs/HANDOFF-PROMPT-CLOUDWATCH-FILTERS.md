# Handoff — CloudWatch Logs filter patterns: JSON and space-delimited

Written 2026-12-09, after the job below was finished and pushed.
Self-contained: assumes no knowledge of the session that did it.

Repo: `/Users/bryananeyrohernandez/nimbus`, branch `main`,
github.com/Asere231/nimbus (public). Done on macOS, which is where
Nimbus is developed and where CI runs from.

## What the job was

Two Intake sub-items from the 2026-12-08 measurement report
(`~/workspace/nimbus-triage/intake-measurement-report.md`, §10), sized
together at 0.75 - 1.0 sessions:

- **10.1 JSON filter patterns** (0.5). `{ $.level = "ERROR" }` →
  400 `InvalidParameterException`, refused by name at
  `logs_filter.go:55-61`.
- **10.2 Space-delimited filter patterns** (0.25 - 0.5).
  `[ip, user, ts]` → the same refusal, naming the other form.

They were one job because the second reuses the first's comparison
evaluator. That turned out to be exactly right, and it is now checkable:
the space-delimited commit does not touch `logs_filter_cond.go` at all.

## What was built

Both are done. Head is `b665704`, three commits:

| Commit | What |
|---|---|
| `217061e` | JSON patterns, over a shared condition evaluator |
| `b0ce153` | Space-delimited patterns, reusing it unchanged |
| `b665704` | ROADMAP, CHANGELOG, eight protocol facts |

Files: `internal/aws/logs_filter_cond.go` (new, shared),
`logs_filter_json.go` (new), `logs_filter_cols.go` (new),
`logs_filter.go` (dispatches on the first character),
plus `logs_filter_json_test.go` and `logs_filter_cols_test.go`.

`parseLogFilter` now returns a `logMatcher` interface and dispatches on
the first character, which is how CloudWatch itself tells the three
forms apart: `{` is JSON, `[` is space-delimited, anything else is the
term language, and empty matches everything.

### What works

- **JSON**: `$.name`, `$.a.b`, `$.arr[0]`, `$.a[0][1]`,
  `$.['cluster.name']`; `=` and `!=` on strings, all six operators on
  numbers; `IS NULL`, `IS TRUE`, `IS FALSE`, `NOT EXISTS`; `&&`, `||`,
  parentheses; `*` as a wildcard in a string literal.
- **Space-delimited**: positional column names, `...`, conditions in any
  slot, `&&`/`||` within a slot, parentheses after the name, and a field
  splitter that honours brackets and double quotes.

### What is refused, and why

Both refusals are Known limits in `docs/ROADMAP.md` with the reasoning,
and both name themselves in the error.

- **`%regex%`**, because **Go's RE2 accepts a strict SUPERSET of
  CloudWatch's dialect**. AWS states "The `(` and `)` operators are not
  supported. You cannot use parentheses to define a subpattern", which
  RE2 allows — so building it on `regexp` would make `%a(b|c)%` work
  against Nimbus and fail against real CloudWatch. Works-locally,
  fails-in-production is the one direction this emulator must not fail
  in, and there is no honest middle: implementing RE2's language under
  CloudWatch's syntax is a different language with the same spelling.
  AWS also caps a pattern at two regexes, which nothing here would
  enforce.
- **`$.*` and `[*]` wildcard selectors**, which carry quotas of their
  own (one per selector, three per compound expression) that nothing
  here tracks.
- **`IS NOT` and `EXISTS`**, because **AWS itself does not support
  them** — "The variables IS NOT and EXISTS currently aren't supported".
  The refusal says whose limit it is. Fidelity rather than a gap.

## The findings worth carrying

**AWS states the precedence, and its own examples prove it.**
`FilterAndPatternSyntax.html`: "Compound expressions support the use of
parentheses ("()") and the following standard order of operations:
() > && > ||". Two of its examples differ ONLY in the parentheses and it
documents the unparenthesised one as matching while the parenthesised
one does not — which cannot both hold under a left-to-right fold, since
that reading makes the first `(true || false) && false`. So the pair is
a documented oracle for the single most important semantic in the job.
A flat left-to-right fold is the bug the DynamoDB condition parser was
rewritten for, and it produces silently wrong rows rather than a missing
feature. `TestJSONPrecedenceBindsAndTighterThanOr` fails when both
precedence levels are collapsed.

**Three space-delimited rules AWS states NOWHERE**, each derived from
the only evidence available and recorded as Nimbus's choice:

1. A line must have **at least** as many fields as the pattern names,
   not exactly as many. AWS's own `[w1=ERROR, w2]` names two columns and
   the line it is documented against has seven, which rules out an exact
   count. It also errs toward matching MORE rather than fewer — away
   from the empty answer that reads as "nothing has been logged yet".
2. The bracket and quote delimiters are **stripped** from a field, or a
   client would have to write `timestamp = "[10/Oct*"` to match a field
   whose content is the timestamp.
3. `&&` binds tighter than `||` here too, and parentheses are accepted
   after the name — AWS states that ordering for the JSON form on the
   same page and leaves this form silent, so the choice is to be the
   same language twice rather than two.

What AWS *does* state, and what makes an Apache line seven fields rather
than thirteen: "Characters between brackets ("[]") and double quotation
marks ("") are considered single fields."

**Every slot declares its own name, so "an undeclared column" is far
narrower than it sounds.** `[ip, user, nosuch = 1]` is well formed — it
declares a third column called `nosuch`. A name can only go undeclared
inside a slot holding more than one comparison, as the second one in
`b = 1 || nosuch = 2` does. Found by my own test asserting the wrong
thing.

**The container guard was dead code.** An explicit "an array or object
never matches" check was written first, and an injection removing it
broke no test — correctly: `logTextOf` and `logNumberOf` already report
false for a container, because neither has a text nor a numeric form,
which is the same fact the guard asserted. It was deleted and the
reasoning kept in its place, as the `az` CA-bundle newline and the
traffic-split zero-share guard were. The behaviour is still pinned by a
test that bites when `logTextOf` is made to render one.

**An injection run in a command that RESTORES the file first proves
nothing.** Two teeth-checks reported "no teeth" for exactly that reason
— the backup was copied back before `go test` ran — and the conclusion
drawn first, that the test was weak, was wrong both times. The same
family as a `-run` pattern that matches no test and an injection that
does not compile. A third really was a bad injection rather than a weak
test: collapsing only `parseOr` left `parseAnd` consuming `&&` first, so
the fold was never introduced. **When an injection reports no teeth, ask
whether it introduced the bug before touching the test.**

## Verification

- `gofmt -l .`, `go vet ./...`, `go test ./...` (19 packages),
  `node --test 'test/ui/*.test.js'` — all clean on macOS.
- Twenty-one injections across the two phases (eleven and ten), each
  biting the test named after it, with the three exceptions explained
  above.
- Live with **aws-cli 1.40.33 / botocore 1.38.34** against a running
  server, for both forms: every operator, nested paths, array indexes,
  `IS NULL`, `NOT EXISTS`, wildcards, both booleans, the
  two-names-against-seven-fields rule, a wildcard reaching inside a
  bracketed field, and every refusal naming itself. A log event that is
  not JSON matched nothing, including `NOT EXISTS`.
- CI read on the pushed SHA `b665704` (not on an earlier commit — check
  the `headSha`): run `48377841648`, **completed/success, 30 of 30
  jobs**, with no non-success job at all — not even the two documented
  flakes.

## What is still open

Nothing from these two items. `docs/ROADMAP.md`'s Intake bullet for
CloudWatch Logs now reads "nothing outstanding", and the Known limits
count went 32 → 33 for the new entry. Intake stays at 2: the CloudWatch
bullet came out of the residual-gap list, which still holds others.

The buildable Intake total is about **15.25 - 27.25 sessions across the
41 sub-items that remain**.

## Do not redo

- These two items — built 2026-12-09, this document.
- The EKS access work — `docs/HANDOFF-PROMPT-EKS-ACCESS.md`, 2026-12-09.
- The seven enforcement gaps —
  `docs/HANDOFF-PROMPT-ENFORCEMENT-GAPS.md`, 2026-12-09.
- The seven items closed by deciding on 2026-12-08 (HSM key types,
  P-256K, V2 signing, numeric minimums, snapshot premium limits, the old
  SAS layouts) — Known limits now.
- The full IaC validation — passed on macOS and Windows, 2026-12-08.
- The stray NUL-files fix — `docs/HANDOFF-PROMPT-NUL-FILES.md`.
- The post-quantum KEX — `docs/HANDOFF-PROMPT-POST-QUANTUM-SSH.md`.
- Anything in `docs/HANDOFF-PROMPT-ARM-IDS.md`'s own "do not redo" list.

## Method, for the next job

Measure first and present one plan; wait for approval before editing.
Test first, then inject the bug and watch the right test fail. Prove it
with the real client. Commit locally as you go and **push only at the
end**, so a rollback stays possible. Run `go test ./internal/core/`
before committing docs — the documentation guards live there, and
`TestTheRoadmapHeadCountsWhatLaterHolds` will catch a head count that
drifted from the entries. **Reading CI means reading the run on the
commit you pushed**: `gh run list` shows several, so check the
`headSha`. Two known non-failures: `test (macos-latest)` sometimes
cancelled with `steps=0`, which means the hosted runner was never
allocated and no step ran — check the step count before blaming a
change; and `terraform azure-functions` has a timer race where a rerun
is the first fix, not a code change.
