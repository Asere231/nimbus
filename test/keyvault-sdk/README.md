# Key Vault SDK for Python harness

Drives the Nimbus **Key Vault data plane** with Microsoft's own client
libraries: `azure-keyvault-secrets` and `azure-keyvault-keys` with an
`azure-identity` `ClientSecretCredential`. azurerm and `az` already prove the vault; this is the
client stack an application links, and the one whose challenge policy is the
strictest about the 401 it expects.

```bash
./bin/nimbus start --enforce-iam              # terminal 1
cd test/keyvault-sdk && ./run.sh              # terminal 2
```

`--enforce-iam` is required, because one check proves that a principal with no
role is refused. Without it nothing is refused, and the harness fails saying so
rather than passing. The harness creates its own vault through ARM
(`rg-kvsdk/kvsdkcheck`) and takes the data-plane address from the vault's
`properties.vaultUri`, as azurerm does. It is safe to run repeatedly against one
server: everything it writes is deleted and purged.

What it checks:

- **the challenge flow**, from Nimbus's own request log (`/api/events`): the
  first request goes out with no token and gets a 401, a token is fetched from
  `/{tenant}/oauth2/v2.0/token`, then the request is retried and succeeds
- set and get the same value; a second version, with the latest and the old one
  both readable (the old one by version id)
- list secrets, and list the versions of one secret
- update properties (enabled, tags, content type) per version and read them back
- a missing secret is `404 SecretNotFound`, the same error `az keyvault secret
  show` prints
- delete is a soft delete: reads 404, the secret is listed as deleted, recover
  brings every version back, purge removes it for good
- **credentials**: the lab client id with a WRONG secret is accepted, because
  Nimbus verifies no client secret (`az login --service-principal` with a wrong
  password is accepted too, so the two clients agree); a client id with no role
  assignment is refused by the vault with `403 Forbidden` naming the principal
  and the `getSecret` data action
- **key rotation**, through `KeyClient`: set a rotation policy and read it back
  exactly, then `rotate_key` makes a new current version whose expiry is the
  policy's `expires_in`, with the old version still readable by id. Automatic,
  trigger-driven rotation is the server's sweep and is pinned by Go tests that
  move the clock (`internal/azure/keyvault/rotation_test.go`); a harness cannot
  wait thirty days

Run it against a server with no earlier `--persist` journal. The challenge
check reads events newer than the highest `seq` in `/api/events`, and `seq`
restarts at 1 in a new process while the replayed journal keeps the previous
process's numbers (`internal/core/events.go`), so after a `--persist` restart
the check sees nothing and fails.

Credentials are Nimbus's lab placeholders (tenant `...0001`, client `...0002`,
secret `nimbus`), not secrets. The CA comes from `~/.nimbus/certs/nimbus-ca.pem`
and is handed to both the SDK transport and MSAL; MSAL's instance discovery is
off, so nothing reaches `login.microsoftonline.com`.

Dependencies are pinned in `requirements.txt`. They live here rather than in the
main Go module, which stays stdlib-only.
