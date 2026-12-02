# Prompt for Claude Code — Nimbus: finish the 15 triaged items + update the docs

Copy/paste this whole prompt into Claude Code in the nimbus project, together with the triage report (`triage-report.md`, attached alongside this prompt). The triage report is the source of truth for line numbers and categories — read it in full first.

---

## 1. What this project is

Nimbus is Bryan's personal offline lab for running IaC locally for enterprise-level cloud architecture study. It is a from-scratch, offline, multi-cloud emulator in Go (stdlib-only main module) — Azure, AWS, and GCP in one process, with a live web visualizer. Real clients drive it unmodified: Terraform, `az`, `aws`, `gcloud`, `kubectl`.

Repo: local path `/Users/bryananeyrohernandez/nimbus`, GitHub `github.com/Asere231/nimbus`, branch `main`. Current release is 0.28.0, commit `3856fd0`.

It exists because at work Bryan has no network access. Offline is not a nice-to-have, it is the whole point.

## 2. What "finished" means — the Enterprise Offline Contract

Work to this definition, not to the raw roadmap. Nimbus is finished when it meets this contract for ANY study project, present or future:

1. **Offline, always.** Zero network at runtime. Nothing to download, no CDN, no image pull, no call to a real cloud endpoint.
2. **Coverage follows designs, not the catalog.** Every resource type used in Bryan's study projects must be handled for real. A future project needing a new type is the next intake, not a failure.
3. **Terraform tells the truth.** Apply, re-apply with no diff, destroy cleanly, restart Nimbus and the state survives intact. No perpetual diffs, no phantom resources, no silent data loss on restart.
4. **Bounded intake for a missing type.** Adding a needed type is a known, small job — spec-derived or hand-modelled, tested with the real client, written up in `CLAUDE.md` — not a redesign.
5. **Docs match reality.** No stale claims. The roadmap, README, LIMITATIONS, RESOURCES, and CHANGELOG must agree with what the code actually does.

Study projects this covers: FreshMarket (regional grocery delivery), TutorLive (online tutoring), TicketLive (ticketing), StayNest (short-term rentals), NovaBank (digital bank, 12M customers, 4 regions), CareLink Health (national healthcare platform, 30M patients), plus future enterprise projects in the same pattern.

## 3. The triage — what you are actually doing

The triage report (read it in full) counted the 64 items under "Later" in `docs/ROADMAP.md` and triaged them against the contract above:

- **A — needed for a present study project: 3 items. Do these first. These are the finish line.**
- **B — likely needed for a future enterprise project: 12 items. Do these after the A items, as the intake queue.**
- **C — known limit / won't fix: 18 items. Do NOT build these. Move them to a documented limits list (see §5).**
- **D — already done: 31 items. Do NOT rebuild these. Strike them from "Later" (see §5) — but keep the B sub-gaps hidden inside them, listed below.**
- **E — needs owner decision: 0 items.**

So the real work is **15 items: 3 now, 12 later.** Not 64.

## 4. Phase 1 — the 3 A items (do these first, in this order)

### A1. L387 — Reconcile stale persisted-store files
A persisted store written before M18 may hold a stale file beside the current one (pre-fsname legacy name vs encoded name). The winner depends on walk order, and startup today only reports ignored files. This violates contract point 3.
Fix: on startup, reconcile the legacy name with the encoded one deterministically — one canonical copy wins, the stale one is removed or migrated, and the result is logged. Add a test that creates a legacy-named file beside an encoded one, restarts, and proves the correct state survives with no ambiguity.

### A2. L421 — Ingest non-container-app sources into Log Analytics
Today only a container app's output is ingested. Diagnostic settings, the AKS monitoring add-on, and the agent ingestion API record nothing. NovaBank's Log Analytics workspace and CareLink's every-access-audited requirement are not served for non-container-app sources.
Fix: ingest logs from diagnostic settings, AKS monitoring, and the agent ingestion API into the workspace, so they survive a restart with `--persist` like workspace rows already do. Prove it with a real client / real log flow, not just a unit test, and record the protocol finding in `CLAUDE.md`.

### A3. L463 — Azure Functions: queue/timer triggers + Apple Silicon
Two parts, both blocking:
(a) **No non-HTTP triggers.** There are no timer or queue triggers, yet TutorLive (Queue → Function → Blob), TicketLive (delayed Queue + Function), StayNest (24h approval / payout via delayed Queue + Function), and NovaBank (Batch Queue → Functions) all rely on Queue-triggered Functions. Add queue and timer triggers so those flows actually run.
(b) **Apple Silicon: Functions do not work at all** (amd64-only host, 503). Bryan's lab machine is a Mac. Fix this if there is any offline-feasible way to do so; if there genuinely is not, prove why with the exact failure, document it as a known limit under contract point 5, and say so plainly in your final summary instead of silently leaving it broken. Do not fake it.

After each A item: run `gofmt`, `go vet`, and the relevant tests, prove it with the real client where applicable, update `CLAUDE.md` with any new protocol finding, and commit that item on its own. Push after each A item so progress is not lost.

## 5. Phase 2 — the 12 B items (intake queue, after the A items)

Do these in the order listed. Each one is bounded intake under contract point 4: implement it, test it with the real client, write up the finding in `CLAUDE.md`, commit it on its own.

1. **L415** — App FQDN has one label; same app name in two environments collides here but is legal in Azure. Matters for NovaBank's 4 regions / CareLink US-then-EU. Gap: no per-environment certificate.
2. **L548** — Approximation written with `.*` grants more than the real role. Only the `setIamPolicy` privilege-escalation permission is audited today; extend the audit to the other over-grants, or document exactly which ones remain unchecked and why.
3. **L622** — EKS, Lambda, and k3s clusters authorize the API call, not what is behind it. Token webhook answers `system:masters` for everyone; Lambda handler calls arrive as root.
4. **L642** — There is no sshd in an instance, on any cloud. The entry itself frames this as feasible work (stdlib has every primitive; host-side proxy design identified). Build it if it stays offline and bounded; if not, say why and leave it in intake.
5. **L663** — Metadata service is not at `169.254.169.254`. AWS/Azure mint no instance credentials (GCP minting via M26 is done). Workload identity is the enterprise pattern a future project will hit.
6. **L938** — DynamoDB has no index projections. Headline gap: a `KEYS_ONLY` index returns the whole item — too much rather than too little, which violates contract point 3.
7. **L979** — EKS has no Fargate, no add-ons, and no access entries. Access entries / aws-auth mapping is the standard least-privilege path for K8s identity in NovaBank/CareLink. (Note: the entry's OIDC/Federated sentences are stale — false since M25 — fix those sentences as part of this item, see §6.)
8. **L1067** — Plan overlays reach the network view, but references into a module call are unresolved (root_module only). Enterprise Terraform uses modules.
9. **L1078** — Deployment waits for a nested deployment but not for every other async resource. Gap: `reference()` on a still-provisioning resource reads an unfilled body.
10. **L1161** — Key Vault: creation + crypto ops shipped since M23. Residuals are bank-grade lifecycle features: key IMPORT (refused by name), HSM types, P-256K, rotation policies (most likely-needed future piece), backup, storage/rng, non-Self issuers.
11. **L1268** — All three blob types work. Residual is Blob snapshots — the point-in-time mechanism, closest to NovaBank's backup story.
12. **L1286** — SAS is enforced in full for account/blob SAS. Residual is the OAuth-based form: user delegation SAS (`skoid`/`sktid`) and stored access policy (`si`) — the Azure best-practice forms a bank-grade NovaBank storage design would plausibly want next.

Plus the one B item from "Left to confirm": **L292 — No Key Vault SDK harness.** Challenge flow is proven vs azurerm + az CLI, not via Microsoft's Python SDKs. Add the harness if it stays offline and bounded.

**Do NOT lose the B sub-gaps inside the D items when you strike them (§6).** File each of these as intake alongside the 12 above: Cloud Run scale-to-zero / jobs / concurrency (L714); Pub/Sub ordering / DLQ / seek / snapshots (L735); GCS lifecycle expiry + customer-managed keys + signed-URL PUT/DELETE (L757); OAuth scope enforcement / impersonation / workload identity federation (L811); EKS authorization (L845); Lambda async Event retry / ESM on-failure destination (L850/L906); CloudWatch JSON + space-delimited filter patterns (L957); GCS lifecycle round-trip-only (L995); trust policy on assume + Lambda resource policy evaluation (L506, B-leaning).

## 6. Phase 3 — documentation (do this as you go, and finish it at the end — do not leave docs for "later")

Documentation is part of the work, not an afterthought. Contract point 5.

1. **M27 close-out.** Decide and declare whether 0.28.0 is Milestone 27 and name it (natural headline: registry credentials decide — Pod Identity Webhook + PKCS#12 certificate secret as supporting pieces). If it is not M27, say what M27 is instead. Then: add M27 close-out prose at the head of `docs/ROADMAP.md` in the M24–M26 pattern, add a prompt file (`docs/prompts/m27-*.md`) as M25/M26 have, add Phase 6 tables covering M21–M27 (phase tables currently stop at M20; M21–M26 are closed in prose + CHANGELOG only), and name the milestone in `docs/CHANGELOG.md` §0.28.0 so changelog and roadmap agree.
2. **Strike the 31 D items from "Later"** (list in the triage report, with line numbers). They document shipped behaviour; keeping them in "Later" is what made the list look like 64 items of work.
3. **Move the 18 C items to a documented limits list** (in `docs/LIMITATIONS.md` / README as appropriate) and remove them from "Later" as work items. They are known limits, not unfinished work.
4. **Fix these contradictions and stale lines** (verified verbatim in the triage report):
   - **Pub/Sub + DynamoDB persistence:** L735 says they survive a restart with `--persist`; L745–746 and L968–969 say they are still memory-only. Check the `--persist` implementation/tests to decide which claim is true, then correct the losing sentences. The persistence fact should live in one place, with the others cross-referencing it.
   - **Registry auth:** ROADMAP L94–95 says "Registry authentication was looked at and deliberately skipped." That is false — 0.28.0 shipped registry auth (`REGISTRY_AUTH=token`). Correct L94–95.
   - **az bicep install:** L289 says it needs a shell without `REQUESTS_CA_BUNDLE`; L1090 says the combined bundle lets it keep working while the variable is set. Run one verification and strike whichever claim loses.
   - **EKS OIDC/Federated:** L979–993 says EKS has no OIDC provider and Federated principals are refused by name — both false since M25. Strike those sentences.
   - **Azure Storage RBAC dataActions:** L506, L1218, L1296 all make the same narrow claim. Consolidate into one entry, strike the duplicates.
   - **Duplicates:** merge L587 + L593 (managed policies).
5. **"Left to confirm" close-out:** verify-then-strike L289 (above); file L292 as intake (above); keep L296 (`examples/multicloud` not in CI) and L305 (Docker-stopped path only unit-tested) as documented deliberate exceptions; close L309 (Windows list — every item has now been run).
6. **Reconcile the counts:** README says "53 more types" spec-derived for Azure vs 56 `spec` rows in `docs/RESOURCES.md`. Fix whichever is stale. After the strike, "Later" should contain only the B intake items (plus their sub-gaps), and the top of the roadmap should state the finished definition (§2 above) and the current counts.
7. **Hygiene (small, do it):** remove the committed `bin/nimbus` binary, the root `eks-kubeconfig` file, the two stale fixture dirs (`internal/azure/functions/app-nimbus-2e247e87/` and `app-nimbus-c5bb3b88/`), and the vendored `__pycache__` `.pyc` files under `examples/terraform/gcp-functions/src/`.

## 7. How to work (project rules — follow these, they are in CLAUDE.md)

- Main module is stdlib-only. Visualizer has no build step, no CDN.
- **Real clients are the spec.** Match what the azurerm provider / `hashicorp/go-azure-sdk` / `aws` / `gcloud` / `kubectl` actually send, not what docs say. Never call real cloud endpoints.
- Plan first, ask Bryan instead of guessing on owner decisions. Test first. Prove with the real client on the owner's machine. Stop at the done criteria for the item.
- Close out each item with `gofmt` / `go vet` / tests, plus any new protocol finding in `CLAUDE.md`, then read CI.
- If a test, a real-client check, or CI fails, say so plainly and fix it or mark the item blocked with the exact failure — do not claim it passes.
- Commit each item separately with a clear message. Push after each A item and at the end of each phase, so nothing is lost if this session ends.
- If you hit a genuine blocker (e.g. A3(b) Apple Silicon has no offline-feasible fix), document the exact failure and the limit, and move on to the next item instead of stalling the whole prompt.

## 8. Final summary (required)

When you finish — or when you run out of room in this session — give a short final summary: which A items are done (with commit hashes), which B items are done / remaining, which docs changes are done / remaining, anything blocked and why, and what the next session should do first. Do not claim anything is done that you did not verify with a test or a real-client run.

---

## 9. IMPORTANT — generate a handoff prompt for a second Claude account (do this at the end, before you stop)

Bryan's weekly usage on THIS Claude account is almost used up. He has a second Claude account he can use to finish this work, but that account has NEVER been used for this project — it has zero context about Nimbus, Bryan, or this session.

So, as your last step in this session, generate a NEW, fully self-contained prompt for that second account, and:

1. **Write it to a file in the repo:** `docs/HANDOFF-PROMPT.md` (create it; commit it and push it, so the second account can pull it from GitHub).
2. **Also print the FULL text of that prompt in your final message**, so Bryan can copy-paste it directly into the second account even without pulling the file.

The handoff prompt must assume the reader knows NOTHING. It must include, in full (do not just say "see the triage report" or "see CLAUDE.md" — the second account will have the repo, but the prompt itself must still state the essentials):

- What Nimbus is, where it lives (local path + GitHub URL + branch), what language/stack it is, and how to run it and run its tests (the exact commands, from README / CLAUDE.md).
- The finished definition from §2 above, in full — the Enterprise Offline Contract, all 5 points — and that Bryan's goal is running IaC locally offline at work with no network.
- The study projects it has to serve (list them, §2 above).
- The triage result: 64 Later items → 3 A now, 12 B later, 18 C limits, 31 D done, 0 E. Include the full A list and B list with their line numbers and what each one needs, and the docs work from §6 that is still outstanding.
- **Exactly what YOU did in this session:** which items you completed (with commit hashes), which you started but did not finish (with where you stopped and what the next step is), which you did not start, and any blockers you hit with the exact error/failure.
- **What remains, in order:** the remaining A items first, then B items, then docs. Be specific — file paths, line numbers, test names, and how to verify each one (test command / real-client check).
- The project rules from §7 above (stdlib-only, real clients are the spec, never call real cloud endpoints, test first, prove with the real client, gofmt/vet/test + CLAUDE.md on close-out).
- A note that the second account should ALSO end its session by generating its own handoff prompt in the same way (write an updated `docs/HANDOFF-PROMPT.md`, commit/push it, and print it in full), so the work can keep handing over cleanly if it runs out of usage too.
- The instruction to give a short final summary (as in §8) before stopping.

Do NOT put any API key, token, password, or secret in the handoff prompt. Do NOT invent progress you did not make — if an item is not verified, say it is not verified and say what verification is still needed.
