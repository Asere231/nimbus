# Milestone 26 — GCP OAuth and token exchange

## Goal

A real GCP client authenticates with a **service-account key Nimbus
issued**, exchanges it for an access token through Nimbus's own token
endpoint, and uses that token for every later call — with the assertion's
RS256 signature genuinely deciding, so a forged key is refused. Code
running inside Nimbus (a VM, a pod, a Cloud Run container) gets a token
from the **metadata server** with no key file at all.

This is the last place in the project where a cloud's credentials are
taken entirely on faith.

## Why this is the last milestone

Azure's data plane enforces a SAS (M22), AWS verifies a projected
service-account token (M25). GCP's bearer token is still handed to the
provider directly and never looked at: `internal/gcp/principal.go` reads
the token AS the policy member string, character for character. That is
a neat trick with no state behind it, and it is also why `--enforce-iam`
on GCP tests a policy rather than a credential.

## What was measured before planning (the crux, settled)

All of this with the real clients on 2026-11-29, before any code.

### The credential names the endpoint — there is no override to find

`google-auth` **requires** `token_uri` from a service-account key file
(`_load_credentials_from_file` → `require=["client_email", "token_uri"]`
in `google/oauth2/service_account.py`) and POSTs the JWT-bearer flow
there. So a key file whose `token_uri` is a Nimbus URL is all it takes;
unlike every other GCP surface, there is no `*_custom_endpoint` involved
and none is needed.

Proven both ways against a recording listener on `127.0.0.1:4799`:

| client | how | result |
|---|---|---|
| gcloud 592.0.0 | `auth activate-service-account --key-file`, then `auth print-access-token` | printed the token the listener minted |
| google provider 6.x | `credentials = file("key.json")` | applied a `google_compute_network` through it |

Both send `POST` with `Content-Type: application/x-www-form-urlencoded`,
`grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer` and a single
`assertion`, RS256-signed with the key file's `private_key` and carrying
its `private_key_id` as `kid`.

### The two clients disagree about `aud`, and the difference matters

- **gcloud** hard-codes `aud: https://oauth2.googleapis.com/token` — the
  REAL Google URL — even though it is posting to localhost.
- **the provider** uses the `token_uri` it was given:
  `aud: http://localhost:4799/token`.

So Nimbus must accept both and **must not validate `aud` against its own
URL**. Requiring its own URL rejects gcloud; requiring Google's rejects
Terraform. This is the shape of finding this project exists to collect:
one flow, two clients, two different values for the field a careless
implementation would check first.

### Two request shapes behind one grant type

- `scope=<space-separated>` → wants an **access token**.
- `target_audience=<client id>` → wants an **ID token**. gcloud sends
  this during `activate-service-account`, with its own OAuth client id
  (`32555940559.apps.googleusercontent.com`), to validate the credential
  before storing it.

A response carrying `access_token` satisfied the activation step here,
but a `target_audience` request should answer with `id_token` to be
faithful.

### Two stale claims this milestone falsifies

- `internal/gcp/iam.go`: keys are unmodelled because "creating one would
  mean minting a private key nobody can use". That is precisely what
  works — the measurement above used exactly such a key.
- `internal/gcp/metadata.go`: "Nimbus mints no tokens — there is no OAuth
  here at all", and the gap has been named in that comment since
  Milestone 11.

Both are the kind of claim CLAUDE.md warns about: a sentence nobody read
because nothing failed.

## Decisions taken (owner, before planning)

1. **The signature DECIDES.** Nimbus mints the key itself
   (`serviceAccounts/{email}/keys:create`), keeps the public half, and
   verifies the assertion's RS256 signature — so a key Nimbus did not
   issue is refused. The asymmetry is the same one the SAS work found:
   an emulator can honestly check what it issued, and nothing else.
2. **Scope is the key flow plus the metadata server.** Impersonation
   (`generateAccessToken`) and workload identity federation are out:
   WIF's credential config is a different file format that has not been
   measured, and an unmeasured unknown inside a milestone is how a
   milestone stops finishing.

### Assumed, not asked

A **member-shaped token keeps working**. `principal.go`'s rule — the
token IS the member — stays, so every existing example, test and CI job
is unchanged and this milestone can only add a path. An opaque
`ya29.`-shaped token resolves through a token registry instead.

## Done criteria

1. `gcloud auth activate-service-account` with a Nimbus-issued key, then
   `gcloud compute networks list`, works end to end with no
   `access_token` anywhere.
2. The google provider applies with `credentials` rather than
   `access_token`, plans clean afterwards, and destroys.
3. An assertion signed by a key Nimbus did not issue is REFUSED, with
   OAuth's own error shape (`invalid_grant`), and so is an expired one.
4. A container started by Nimbus fetches a token from the metadata
   server at `.../service-accounts/default/token` and uses it.
5. With `--enforce-iam`, a token minted for a service account is subject
   to that service account's bindings — the credential decides who you
   are, and the policy decides what you may do.
6. An example, and a CI job that runs it on Linux.

## Risks, stated rather than hidden

- **`gcloud auth login` is out of reach** and always will be: it needs a
  browser and a round trip to real Google. `activate-service-account` is
  the offline path, and the docs should say so rather than leaving
  someone to discover it.
- **A key that does not survive a restart is worse than no key**, because
  the failure arrives much later than the cause — the log-group index and
  `vm.Engine.Reattach` lesson. Keys need persisting with `--persist`, and
  the divergence stating plainly what happens without it.
- **gcloud writes credentials into its own config directory.** Measuring
  it must use `CLOUDSDK_CONFIG` pointed somewhere disposable, or it
  leaves an activated service account in the owner's real gcloud state.
