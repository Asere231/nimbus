# Nimbus ROADMAP triage against the Enterprise Offline Contract

Source: `/Users/bryananeyrohernandez/nimbus/docs/ROADMAP.md` (1,319 lines, read in full via upload from the Mac) and `docs/CHANGELOG.md` (0.28.0 / 0.27.0 / 0.26.0 / 0.23.0 sections read). Read-only; nothing written to the Mac.

## Finished definition used (agreed 2026-12-02, kept in memory, NOT in the repo)

Nimbus is Bryan's personal offline lab to run IaC locally for enterprise architecture study, at work with no network. Finished = Enterprise Offline Contract for ANY study project, present or future:
1. Offline, always — zero network at runtime.
2. Coverage follows designs, not the catalog.
3. Terraform tells the truth — apply, re-apply no diff, destroy clean, restart state survives.
4. Bounded intake for a missing type a future project needs.
5. Docs match reality.

Study projects: FreshMarket, TutorLive, TicketLive, StayNest, NovaBank, CareLink Health, plus future enterprise projects in the same pattern.

## Counts

64 top-level "Later" items (lines 363–1302, verified by counting column-0 bullets; the per-part brief numbering was off, so items are keyed by line number below).

| Category | Count |
|---|---|
| A — NEEDED for a present study project | 3 |
| B — LIKELY NEEDED for future enterprise projects (intake queue) | 12 |
| C — KNOWN LIMIT / WON'T FIX (document it) | 18 |
| D — ALREADY DONE (remove from Later) | 31 |
| E — NEEDS OWNER DECISION | 0 |
| Total | 64 |

Left to confirm (5 items): 1 verify-then-strike (leans D), 1 B, 2 C, 1 D/close. Design decisions still open: none (both entries decided).

## Full triage — Later items

| Line | Title | Cat | Reason / gap |
|---|---|---|---|
| 363 | macOS CI job intermittently CANCELLED | C | GitHub-hosted macOS runner never allocated (steps=0, 15m01s); `gh run rerun --failed` clears it. External CI flake, not a Nimbus defect. |
| 387 | Persisted store written before M18 may hold a stale file | A | Violates (3): pre-fsname bucket can hold a stale copy beside the current one; winner depends on walk order. Gap: no reconciliation of legacy name with encoded one; startup only reports ignored files. |
| 396 | Container app runs EVERY container in its template, minReplicas copies | C | maxReplicas inert, minReplicas:0 runs one copy, no revisions — deliberate offline decisions (nothing local measures load). Document, don't build. |
| 415 | App's FQDN has one label, app names must be unique across environments | B | Same app name in two environments collides here but is legal in Azure; matters for NovaBank 4 regions / CareLink US-then-EU. No present design uses container apps across environments. Gap: no per-environment certificate. |
| 421 | Workspace's logs are bounded | A | Violates (2): only a container app's output is ingested — diagnostic settings, AKS monitoring add-on, agent ingestion API record nothing. NovaBank Log Analytics + CareLink every-access-audited not served for non-container-app sources. |
| 431 | KQL subset (where/project/summarize/…) | D | Recursive-descent where parser + summarize shipped. sum()/avg() refusal justified (no numeric column). Remove. |
| 456 | Workspace's rows survive a restart | D | Persist with --persist shipped for workspaces, CloudWatch events, Pub/Sub, DynamoDB streams. Remove. |
| 463 | Azure Functions WORK | A | (a) No non-HTTP triggers — no timer/queue triggers, yet TutorLive (Queue→Function→Blob), TicketLive (delayed Queue+Function), StayNest (24h approval/payout), NovaBank (Batch Queue→Functions) all rely on Queue-triggered Functions. (b) Apple Silicon: Functions do not work at all (amd64-only host, 503); Bryan's lab machine is a Mac. Vendored-deps / Python-3.11-only are documented limits. |
| 506 | Resource policies ARE evaluated since M17 | C | Not-evaluated list is deliberate: Azure deny assignments have no Terraform driver, cross-account moot with one account, storage RBAC dataActions structurally unenforceable (Shared Key carries no principal). Sub-gap (B-leaning): trust policy on assume + Lambda resource policy (stored only) not evaluated. |
| 541 | Role catalogues are curations, basic roles approximations | C | Transcriptions, not fetched, drift undetected — but fetching is impossible offline (1); unknown roles refuse-and-name, so failure is loud. |
| 548 | Approximation written with .* grants more than the real role | B | setIamPolicy audit (two-sided, fail-if-undeclared) covers the privilege-escalation permission NovaBank least-privilege needs — but only that one permission is checked. Other over-grants unchecked by design. |
| 566 | Ten condition keys and twenty-six operators supported | C | Exclusions (aws:ResourceTag/*, PrincipalOrgID, TagKeys, MultiFactorAuthAge, ForAllValues:/ForAnyValue:) are deliberate refusals-by-name; inventing an answer would fake protection. Tag conditions would be B if a future project adopts ABAC. |
| 587 | Bundling more AWS managed policies is NOT a to-do | C | Explicit won't-fix policy: six bundled, unknown ARNs refuse-and-list; this IS the bounded intake of (4). Duplicate of L593 — merge. |
| 593 | Six AWS managed policies are bundled | D | Six transcriptions shipped; documents done behaviour. Remove (merge with L587). |
| 597 | EC2 actions that name an existing resource now authorize against its ARN | D | Narrow-policy authorisation shipped and measured. Remove. |
| 622 | EKS, Lambda and k3s clusters authorize the API call, not what is behind it | B | No present project exercises in-cluster authz or Lambda execution roles, but future enterprise pattern includes containers/K8s. Gap: token webhook answers system:masters for everyone; Lambda handler calls arrive as root. |
| 628 | All three clouds enforce | D | AWS IAM + Azure RBAC + GCP IAM + resource policies + Azure dataActions since M14/M17 shipped. Remove. |
| 635 | An instance is a container, with everything that implies | C | No study project needs a real kernel/block device/systemd/cloud-init; containers are the deliberate offline architecture. |
| 642 | There is no sshd in an instance, on any cloud | B | No present project needs real SSH (nimbus ssh = docker exec covers lab admin). Entry itself reframes it as feasible WORK (stdlib has every primitive; host-side proxy design identified) — intake queue, not won't-fix. |
| 663 | Metadata service is not at 169.254.169.254 | B | SDK discovery via env vars + GCP credential minting (M26) done. Remainder: AWS/Azure mint no instance credentials. No present project needs it (NovaBank reads secrets from Key Vault), but workload identity is the enterprise pattern a future project will hit. |
| 675 | Cloud Functions Gen 2 runs | D | Gen 2 shipped M24; Gen 1 non-emulation + no Cloud Build are deliberate scope/offline boundaries. Remove. |
| 697 | Cloud Routers and NAT round-trip as state, nothing routes | C | Designs need network topology as config (NovaBank regions/subnets), not actual packet routing. Deliberate limit. (If a future project needs to validate actual traffic blocking, that's a new intake item.) |
| 700 | GCP IAM is enforced | D | Enforced since M14 (project) / M17 (resource bindings) behind --enforce-iam. Remove. |
| 706 | GKE is k3s, most of its surface not modelled | C | No Autopilot / workload identity / private clusters / autoscaling — deliberate; fields round-trip. Same system:masters limit as EKS (see L622/L979). |
| 714 | Cloud Run SPLITS TRAFFIC across revisions | D | Traffic honoured, proven live (91/9 at 90/10). Remove. Sub-gaps (B): no scale-to-zero, no concurrency limit, no CPU/mem limit, no Cloud Run jobs, no gcloud run deploy, no per-tag hostname. |
| 735 | Pub/Sub messages are bounded and SURVIVE a restart | D | Persistence with --persist shipped; non-persisted lease is deliberate (matches real redelivery). Remove. Sub-gaps (B): no ordering guarantee, no dead-letter topic, no seek, no snapshots; push oidcToken recorded, never minted/verified. CONTAINS persistence contradiction (see below). |
| 750 | AKS cluster's node resource group dies with its cluster | D | Shipped, pinned by TestTheNodeResourceGroupDiesWithTheCluster. Remove. |
| 757 | GCS object versioning is a real history now; what it still lacks is lifecycle | D | Versioning + verified signed URLs shipped. Remove. Sub-gaps (B): no lifecycle expiry of noncurrent generations (matters for NovaBank-style archive/retention on GCP); no customer-managed keys; signed URLs not for PUT/DELETE/resumable, no x-goog-signedheaders beyond host, no V2. |
| 811 | OAuth works, since Milestone 26 | D | JWT verification, ya29. tokens, metadata minting shipped M26. Remove. Sub-gaps (B): no scope enforcement, no generateAccessToken impersonation, no workload identity federation, no /oauth2/v1/certs. (gcloud auth login is C — needs browser + real Google.) |
| 824 | Every example's lock file now covers four platforms, test keeps it that way | D | Fixed; TestEveryExampleLocksEveryPlatform enforces it. Remove. |
| 845 | EKS node groups are still k3s agent containers, not instances | C | Nodes-not-instances + NAT-recorded-not-routing are deliberate k3s limits; IAM enforcement done. Sub-gap (B): no EKS authorization at all (aws-auth ConfigMap / IAM role mapping not modelled). |
| 850 | Lambda publishes versions, has aliases and has LAYERS | D | Versions/aliases/layers/ESM/Function URLs/reserved concurrency shipped, CLI-proven. Remove. Sub-gap (B): async (Event) invocations run immediately with no retry behaviour (cf. DLQ/retry patterns in TicketLive/NovaBank). Provisioned concurrency reserving nothing, layer policy unenforced are deliberate (C). |
| 906 | DynamoDB streams work, and an event source mapping consumes them | D | Streams + ESM shipped; sequence counter seeded from disk. Remove. Sub-gaps (B): no filter criteria, no on-failure destination (DLQ equivalent), no bisect-on-error, no parallelisation factor; failed batch retried then skipped (documented divergence from real Lambda blocking the shard). Party to persistence contradiction. |
| 928 | DynamoDB TTL expires items, removal reaches the stream | D | Sweeper works, expiry reaches stream stamped with service principal. Remove. |
| 938 | DynamoDB has no index projections | B | Condition-expression half done, but headline gap live: KEYS_ONLY index returns the whole item — too much rather than too little. No present project uses DynamoDB GSIs, but a future AWS project will, and wrong query results violate (3). |
| 957 | CloudWatch Logs keeps 10,000 events per stream, SURVIVE a restart | D | 10k/stream, persistence, TEXT filterPattern, retention sweeper shipped. Remove. Sub-gap (B): JSON ({ $.level = "ERROR" }) and space-delimited filter patterns refused by name. CONTAINS false persistence claim (see below). |
| 979 | EKS has no Fargate, no add-ons and no access entries | B | No present design uses Fargate/add-ons, but EKS access entries / aws-auth mapping is the standard least-privilege path for K8s identity in NovaBank/CareLink. Gap: token webhook authenticates every request as system:masters; in-cluster authorization not modelled. Entry's OIDC/Federated sentences are stale (false since M25). |
| 995 | S3 lifecycle rules stored, served and applied | D | Sweep implemented, takes now, tested 8 days out; un-appliable rules refused by name. No design requires a lifecycle rule to fire live (S3 minimum 1 day; NovaBank archive is a batch Function). Remove. Residual (small B): GCS rules only round-trip, nothing ever expires there. |
| 1009 | S3 object versioning is a real history now | D | History, delete markers, Suspended, ?versions shipped. Remove. Residuals (none required by present designs): no lifecycle expiry of noncurrent versions, no MFA delete, batch delete naming version ids authorized as s3:DeleteObject alone. |
| 1028 | Presigned URL's signature is not verified, though expiry and identity now are | C | Structural: base credentials have no secret, so signature cannot be recomputed; verifying only AssumeRole-derived keys would make one failure mean two things. A forged SigV4 URL with valid expiry/identity would be accepted — state plainly in docs. |
| 1037 | Runs are inferred from gaps, not announced | C | Heuristic (core.RunGap 30s) can merge/split runs; only activity feed/timeline affected, not apply/destroy truth. nimbus run -- terraform apply wrapper is optional polish. |
| 1043 | Run from before this was built replays without its baseline | C | Unrecoverable by definition; new runs complete, so (3) holds going forward. Won't fix. |
| 1048 | Activity feed is seeded from the JOURNAL when there is one | D | Shipped (core.Bus.RecentEvents reads journal, excludes kind:"snapshot"). Remove. |
| 1056 | Plan overlay's type tables are complete for the examples, test keeps them that way | D | Shipped; TestEveryExampleTypeIsAccountedForInThePlanOverlay reads examples' own .tf files. Remove. |
| 1067 | Plan overlays reach the network view, pending subnets included | B | Core shipped, but references into a module call are unresolved (root_module only). Enterprise Terraform uses modules (e.g. NovaBank-pattern app/platform modules), so plausible future intake. |
| 1078 | Deployment waits for a NESTED deployment but not for every other async resource | B | Nested deployments awaited (common outputs case); waiting for every async resource (e.g. VM Hook.Provision still running) is bigger, unmeasured. Gap: reference() on a still-provisioning resource reads an unfilled body — a (3) gap in that one path. |
| 1086 | Kubernetes view checked against fixture and a real cluster on each of the three clouds | C | Lab clusters are a handful of objects by design; big-cluster layout/pagination untested because no study project deploys a big lab cluster. Revisit only if a future project runs a large lab cluster. |
| 1090 | REQUESTS_CA_BUNDLE replaces the trust store… nimbus az register now writes a COMBINED bundle | D | Combined bundle shipped (~/.nimbus/certs/nimbus-ca-bundle.pem), measured 200 vs TLS failure. Remove. (Contradicts L289 — see below.) |
| 1100 | Deployments work at ALL FOUR ARM scopes | D | All four scopes proven with real az; nested deployments work, outputs resolve. Remove. templateLink correctly unimplemented (would fetch over network, violates (1)); Complete mode unimplemented, no design uses it. |
| 1131 | Resource group's location is immutable now, as in real ARM | D | Shipped with measurement: 409 naming both locations, normalised comparison, ForceNew replace proven end to end. Remove. |
| 1157 | Two spec types have nothing to fill | D | Not work at all: Microsoft.Compute/sshPublicKeys and Microsoft.Sql/servers/firewallRules genuinely declare no read-only field and no default. Remove. |
| 1161 | Key Vault emulates secrets, keys and certificates | B | Creation + crypto ops (sign/verify/encrypt/decrypt/wrap/unwrap, RSA+EC) shipped since M23; Key Vault is central to NovaBank/CareLink. Residuals are bank-grade lifecycle features, plausible future intake: key IMPORT refused by name (stdlib lacks legacy PKCS#12 KDF + RC2-40), HSM types, P-256K, rotation policies (most likely-needed future piece), backup, storage/rng, non-Self issuers. |
| 1176 | Certificate's SECRET is a real PKCS#12 | D | Shipped, verified with openssl 4.1.0 against a live-served PFX; confirmed in CHANGELOG 0.28.0. Remove. (PKCS#12 IMPORT residual belongs to L1161.) |
| 1194 | Registry's credentials DECIDE now | D | Shipped in 0.28.0 (CHANGELOG: anonymous pull refused, wrong password refused, docker login succeeds). Remove. admin_enabled=false deliberately not refused; no signing key = runs open as before — deliberate, documented. |
| 1218 | Azure role assignments ARE enforced | D | Shipped since M14 (scope inheritance) + M17 (Key Vault dataActions); SAS + PublicAccess since M22. Remove. Storage exception is the L1296 item (duplicate, not a separate gap). |
| 1233 | Mid-apply restart fails the apply | C | Structural: request never arrives while port closed; surviving it would mean holding the listener open across a restart. Restart *state* surviving (M19, def. 3) is separate and done — only the in-flight apply fails. Won't fix. |
| 1238 | Cluster contents come from the Kubernetes WATCH API | D | Shipped and measured (LIST then WATCH from resourceVersion; 410/dropped/unreadable re-LIST; ~2s-lived pod captured). Remove. |
| 1256 | SYSTEM namespaces are hidden | C | Deliberate design decision: k3s runs ~10 own pods that would bury the user's deployment. Document, don't "fix". |
| 1264 | Certificates expire yearly now | D | Reissue logic shipped (EnsureCerts reissues leaf within 30 days, keeps trusted CA). Remove. Verification gap only: tested by deleting the leaf, never by waiting a year (inherent). |
| 1268 | All three blob types work | B | Page/append/block shipped, proven with real az (incl. SAS a vs w). Residual is Blob snapshots — the point-in-time mechanism, closest to NovaBank's backup story — refused by name. Bounded future intake, not blocking now (backup is via Blob Backup/archive batch, not snapshots). Also: page-blob tiers unmodelled; sequence number reported but never used in a condition. |
| 1286 | SAS is enforced in full | B | Account/blob SAS shipped since M22 (signature, window, permissions, scope, sip, spr, unconditional). Residual is the OAuth-based form: user delegation SAS (skoid/sktid) and stored access policy (si) refused by name — the Azure best-practice forms a bank-grade NovaBank storage design would plausibly want next. Also refused: sr=d, service versions older than 2015-04-05, service SAS for queue/table/file. |
| 1296 | Azure Storage RBAC dataActions are still unevaluated | C | Structural known limit, same as L506/L1218: Shared Key carries no principal; enforcing would mean requiring OAuth on the storage data plane and breaking every storage example. Won't fix as stated. Consolidate with L506/L1218 into one entry. |
| 1300 | Table $filter supports eq joined by and | C | Deliberate fail-open documented choice ("matches everything rather than excluding on a guess"). No study design specifies a richer Table filter. Note: any other operator matches everything — a query that should exclude returns too much, silently. |
| 1302 | Visualizer re-renders on requestAnimationFrame | D | Shipped: visibilitychange listener draws immediately on return; verified in a real browser by stubbing rAF. Remove. Timer fallback deliberately rejected. |

## Left to confirm (L287–360)

| Line | Item | Verdict |
|---|---|---|
| 289 | az bicep install needs a shell without REQUESTS_CA_BUNDLE | Verify then strike (leans D). Contradicts L1090: combined bundle is supposed to make az bicep install keep working while the variable is set. Does it succeed with the combined bundle set? If yes, strike; if no, L1090's claim is wrong. A verification run, not an owner decision. |
| 292 | No Key Vault SDK harness | B. Test-coverage gap only: challenge flow proven vs azurerm + az CLI, not via Microsoft's Python SDKs (unlike test/storage-sdk for blobs/queues/tables). Key Vault central to NovaBank/CareLink, so plausible future intake; runtime behaviour not in doubt. |
| 296 | examples/multicloud is not in CI | C. Deliberate documented exception: 3× k3s at once is a heavy new CI job; verified on owner's machine instead (12 resources, 3 clouds, --enforce-iam ON, apply/plan-clean/destroy, no containers left). Flag-off path for four examples IS in CI. Revisit only if multicloud regresses. |
| 305 | Docker-stopped path is only unit-tested | C. Deliberate: stopping Docker Desktop mid-session would disrupt the machine; ARM error + feed note covered by a test against the Fake. Nothing further short of a disruptive live test. |
| 309 | Windows is no longer the gap to trust least / Every item on the Windows list has now been run | D / close. All four --enforce-iam examples, az deployment with real Bicep compile, gcp-gke, azure-aks, test/storage-sdk, interactive nimbus ssh, az aks get-credentials, azure-app Windows local-exec newline bug (fixed with &&) — all run. Close it. |

## Design decisions still open (L270–286)

None open. Both entries decided (data-plane DNS: none, none needed; engine lifecycle settled by --persist), kept as record. Optionally rename heading to "Decided" — cosmetic only.

## Milestones

- Phase tables stop at M20 (Phases 1–5, all struck through done). No Phase 6 / no table past M20 anywhere in the file.
- M21–M26 closed in prose + CHANGELOG only, not in roadmap tables. ROADMAP head: "Milestone 26 is done" (L28), "Milestone 25 is done" (L62), "Milestone 24 is done" (L98). M21–M23 closed in CHANGELOG 0.23.0 (2026-11-24, "Three milestones in one release": M21 Windows-on-Apple-Silicon, M22 SAS, M23 Key Vault crypto), mentioned in ROADMAP body (M22 L532, M23 L1161, M21 L273/281), but no roadmap close-out section or table row. CHANGELOG 0.23.0 also states 0.21.0/0.22.0 do not exist as releases (minor version tracks milestone number only from 0.20.0).
- M27: no section anywhere. No "Milestone 27"/"M27" string in ROADMAP (verified by grep). CHANGELOG 0.28.0 (2026-12-02) ships substantial work — registry credentials decide (RS256 token realm), EKS Pod Identity Webhook, certificate SECRET as real PKCS#12, registry realm probe, startup .tmp race fix, orphan-subnet strip — but never names it a milestone, gives it no number or prompt file. 0.28.0 is shipped but undeclared as M27. CHANGELOG 0.27.0 = M26 GCP OAuth; 0.26.0 = M25 EKS OIDC/IRSA (incl. note "Nimbus does not run the EKS Pod Identity Webhook" — superseded by 0.28.0).

### M27 close-out list
1. Decide and declare whether 0.28.0 is Milestone 27 and name it (natural headline: registry credentials decide — Pod Identity Webhook + PKCS#12 certificate secret as supporting pieces). If not M27, say what M27 is instead.
2. Add M27 close-out prose at the head of ROADMAP in the M24–M26 pattern, plus a prompt file (docs/prompts/m27-*.md) as M25/M26 have.
3. Add phase tables past M20 (a Phase 6 covering M21–M27), or otherwise give M21–M27 table rows.
4. Correct stale lines: L94–95 (registry skipped), L979–993 (EKS OIDC/Federated claims), L289 vs L1090 (bicep), consolidate L506/L1218/L1296 into one Storage-RBAC entry.
5. Strike the 31 D items from Later and re-file the B residuals as intake items (module-call plan refs, async-resource deployment wait, Key Vault import/rotation, Blob snapshots, user-delegation SAS, EKS access entries, Key Vault SDK harness).
6. Name the milestone in CHANGELOG 0.28.0 if 0.28.0 is M27, so changelog and roadmap agree.

## Contradictions / duplicates

1. **Pub/Sub + DynamoDB persistence — real, unresolved from the file alone.** L735: Pub/Sub messages "SURVIVE a restart with --persist, as … DynamoDB's stream records do." L745–746 (same entry): "Only DynamoDB stream records are still memory-only." L906: DynamoDB records "SURVIVE a restart with --persist. They used not to…" L968–969 (CloudWatch entry): "Pub/Sub messages and DynamoDB stream records are still memory-only." Pub/Sub: survives in one place, memory-only in one. DynamoDB: survives in two places, memory-only in two (incl. self-contradiction inside the Pub/Sub entry). Needs a check of the --persist implementation/tests; most likely delete the stale "still memory-only" lines at L745–746 and L968–969 if persistence is real. Docs-match-reality (def. 5) defect, not an owner decision.
2. **Registry auth — direct contradiction.** ROADMAP L94–95: "Registry authentication was looked at and deliberately skipped." CHANGELOG 0.28.0 + ROADMAP L1194: registry credentials DECIDE via REGISTRY_AUTH=token. L94–95 is false as written; correct it (the htpasswd/bcrypt closure is still true; the skip is not).
3. **Azure Storage RBAC dataActions — triplication, not substantive contradiction.** L506, L1218, L1296 all now make the same narrow claim (Shared Key carries no principal; Key Vault dataActions enforced; SAS/PublicAccess enforced). Agree; consolidate into one entry, strike L1296 as duplicate.
4. **EKS entry self-flags its own staleness (L979–993).** Says EKS has no OIDC provider and Federated principals "are refused by name today" — both false since M25; entry itself notes M25's close-out didn't catch it. Strike those sentences; Fargate/add-ons/access-entries remainder stands (B).
5. **az bicep install — L289 vs L1090.** L289: needs a shell without REQUESTS_CA_BUNDLE. L1090: combined bundle lets az bicep install keep working while it is set. One is stale; verification run decides.
6. **Duplicates/overlaps:** L587 vs L593 (managed policies — policy + factual companion, merge); L421 vs L456 (workspace logs — resolved contradiction, both now agree rows survive); L506 vs L1218 vs L1296 (above); L421 vs L463 (same monitoring gap from opposite sides: workspace ingests only container apps; Functions logs stay in container console — consistent, not contradictory); L735/L906/L957 persistence duplication is what let the contradiction drift — after fixing, the persistence fact should live in one place, others cross-reference.

## Recommended finish list

All A items + M27 close-out + the Left-to-confirm verification that blocks docs-truth:
1. **L387 — reconcile stale persisted-store files** (pre-M18 legacy names vs encoded names; startup only reports them today). Violates (3).
2. **L421 — ingest non-container-app sources into Log Analytics** (diagnostic settings, AKS monitoring add-on, agent ingestion API). NovaBank Log Analytics + CareLink audit. Linked to L463 Functions logs.
3. **L463 — Azure Functions: queue/timer triggers + Apple Silicon.** Queue/timer triggers are load-bearing for TutorLive, TicketLive, StayNest, NovaBank (all Queue→Function). Apple Silicon 503 blocks Bryan's own Mac lab.
4. **M27 close-out (6 steps above)** — declare 0.28.0 = M27 (or say what M27 is), head prose + prompt file, Phase 6 tables M21–M27, correct stale lines, strike 31 D items, name milestone in CHANGELOG.
5. **Resolve the persistence contradiction** (L735/L745/L906/L968) by checking --persist implementation/tests, then correcting the losing sentences — docs-match-reality (def. 5).
6. **Verify L289 bicep vs L1090 combined bundle** — one verification run; strike whichever claim loses.

Everything else is either already done (31 D — strike), a documented known limit (18 C — keep as a limits list, not a backlog), or intake queue (12 B + the B sub-gaps inside D items + Key Vault SDK harness — file as intake, build when a study project actually needs it).

### B intake queue (top-level, 12)
L415 FQDN one label (multi-env); L548 .* audit beyond setIamPolicy; L622 in-cluster/Lambda execution authz; L642 real sshd (host-side proxy design); L663 AWS/Azure instance-credential minting; L938 DynamoDB index projections; L979 EKS Fargate/add-ons/access entries; L1067 module-call plan refs; L1078 wait for every async resource; L1161 Key Vault import/rotation/HSM; L1268 Blob snapshots; L1286 user-delegation SAS / stored access policy. Plus L292 Key Vault SDK harness.

### B sub-gaps inside D items (do NOT lose these when striking the D items)
Cloud Run scale-to-zero/jobs/concurrency (L714); Pub/Sub ordering/DLQ/seek/snapshots (L735); GCS lifecycle expiry + CMK + signed-URL PUT/DELETE (L757); OAuth scope enforcement / impersonation / WIF (L811); EKS authorization (L845); Lambda async Event retry / ESM on-failure destination (L850/L906); CloudWatch JSON + space-delimited filter patterns (L957); GCS lifecycle round-trip-only (L995); trust policy on assume + Lambda resource policy evaluation (L506, B-leaning).
