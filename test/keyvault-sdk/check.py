#!/usr/bin/env python3
"""Drive Nimbus's Key Vault data plane with the real Azure SDK for Python.

The vault's challenge flow was proven against azurerm and the `az` CLI; this
is the third client stack, and the one an application actually links:
`azure-keyvault-secrets` with an `azure-identity` credential. The SDK sends
its first request with NO token on purpose, reads the authority out of the
401 it gets back, fetches a token from that authority and retries -- so a
vault that skipped the challenge, or answered it in the wrong shape, fails
here before any secret is read.

Usage:

    ./bin/nimbus start --enforce-iam          # terminal 1
    cd test/keyvault-sdk && ./run.sh          # terminal 2

`--enforce-iam` is required: one check proves a principal with no role is
REFUSED, and without enforcement nothing is ever refused. The harness says so
rather than passing.

The vault is created through ARM by the harness itself, so nothing else has to
be applied first. Credentials are Nimbus's lab placeholders, not secrets.
"""

import argparse
import json
import os
import socket
import ssl
import sys
import urllib.error
import urllib.request

SUBSCRIPTION = "00000000-0000-0000-0000-000000000000"
TENANT = "00000000-0000-0000-0000-000000000001"
LAB_CLIENT = "00000000-0000-0000-0000-000000000002"  # Nimbus's default, unrestricted
LAB_SECRET = "nimbus"  # placeholder; Nimbus does not check it (see check_credentials)
# A principal nothing has been granted to. Under --enforce-iam it is a real,
# distinct identity with no role assignments -- the "wrong credential" that
# Nimbus can actually tell apart.
UNASSIGNED_CLIENT = "11111111-1111-1111-1111-111111111111"

VAULT_SUFFIX = "vault.nimbus.localhost"
RESOURCE_GROUP = "rg-kvsdk"
API = "2023-07-01"


def ca_path() -> str:
    return os.path.join(os.path.expanduser("~"), ".nimbus", "certs", "nimbus-ca.pem")


def step(name: str) -> None:
    print(f"  -> {name}", flush=True)


def arm(base: str, path: str, ctx: ssl.SSLContext, method: str = "GET", body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"{base}{path}", data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, context=ctx) as res:
        raw = res.read()
        return json.loads(raw) if raw else None


def ensure_vault(port: int, vault: str, ctx: ssl.SSLContext) -> str:
    """Create the vault through ARM and return the URI ARM reports for it.

    The data-plane address comes from properties.vaultUri -- the same place
    azurerm takes it from -- rather than being composed here, so a change to
    how Nimbus addresses vaults shows up as a failure instead of a harness
    that quietly agrees with itself.
    """
    base = f"https://localhost:{port}"
    rg = f"/subscriptions/{SUBSCRIPTION}/resourcegroups/{RESOURCE_GROUP}"
    arm(base, f"{rg}?api-version=2021-04-01", ctx, "PUT", {"location": "eastus"})
    body = arm(
        base,
        f"{rg}/providers/Microsoft.KeyVault/vaults/{vault}?api-version={API}",
        ctx,
        "PUT",
        {
            "location": "eastus",
            "properties": {
                "tenantId": TENANT,
                "sku": {"family": "A", "name": "standard"},
                "enableRbacAuthorization": True,
            },
        },
    )
    return body["properties"]["vaultUri"]


def credential(port: int, client_id: str, secret: str):
    from azure.identity import ClientSecretCredential

    # authority: Nimbus's own token endpoint, https://localhost:{port}/{tenant}.
    # disable_instance_discovery: otherwise MSAL validates an unknown authority
    # against the real login.microsoftonline.com first -- the same switch `az`
    # needs (core.instance_discovery=false). Leaving it on would reach the
    # internet, which this harness must never do.
    return ClientSecretCredential(
        TENANT,
        client_id,
        secret,
        authority=f"https://localhost:{port}",
        disable_instance_discovery=True,
    )


def secret_client(vault_uri: str, cred, ca: str):
    from azure.keyvault.secrets import SecretClient

    return SecretClient(vault_url=vault_uri, credential=cred, connection_verify=ca)


def events_since(ui_port: int, after_seq: int) -> list:
    """Read Nimbus's own request log: what the server actually saw.

    /api/events is a server-sent event stream seeded with the recent backlog
    and then held open, so it is read until it goes quiet.
    """
    out = []
    try:
        with urllib.request.urlopen(f"http://localhost:{ui_port}/api/events", timeout=1.5) as res:
            for raw in res:
                line = raw.decode().strip()
                if not line.startswith("data:"):
                    continue
                ev = json.loads(line[len("data:"):])
                if ev.get("kind") == "request" and ev.get("seq", 0) > after_seq:
                    out.append(ev)
    except (socket.timeout, TimeoutError):
        pass
    except urllib.error.URLError as err:
        if not isinstance(getattr(err, "reason", None), (socket.timeout, TimeoutError)):
            raise
    return out


def last_seq(ui_port: int) -> int:
    evs = events_since(ui_port, -1)
    return max((e.get("seq", 0) for e in evs), default=0)


def expect_http_error(fn, status: int, code: str):
    """Run fn, require the SDK to raise for exactly this status and error code."""
    from azure.core.exceptions import HttpResponseError

    try:
        fn()
    except HttpResponseError as err:
        got_code = getattr(err.error, "code", None) if err.error else None
        assert err.status_code == status and got_code == code, (
            f"expected {status} {code}, got {err.status_code} {got_code}: {err.message}"
        )
        return err
    raise AssertionError(f"expected {status} {code}, but the call succeeded")


def check_challenge(port: int, ui_port: int, vault_uri: str, ca: str) -> None:
    """The first call goes through the challenge, and the server saw all of it."""
    step("first call: 401 challenge, token from Nimbus, then the retry")
    before = last_seq(ui_port)
    client = secret_client(vault_uri, credential(port, LAB_CLIENT, LAB_SECRET), ca)
    client.set_secret("challenge-probe", "ok")
    seen = [(e["method"], e["path"], e["status"]) for e in events_since(ui_port, before)]
    print(f"     nimbus saw: {seen}")

    token_path = f"/{TENANT}/oauth2/v2.0/token"
    # The challenge request carries no token and no body; azure-keyvault's
    # policy sends it first precisely to learn where to get a token.
    i_401 = next((i for i, s in enumerate(seen)
                  if s[1].startswith("/secrets/challenge-probe") and s[2] == 401), None)
    assert i_401 is not None, f"no unauthenticated request was challenged: {seen}"
    i_tok = next((i for i, s in enumerate(seen)
                  if i > i_401 and s == ("POST", token_path, 200)), None)
    assert i_tok is not None, f"no token was fetched from Nimbus after the challenge: {seen}"
    i_ok = next((i for i, s in enumerate(seen)
                 if i > i_tok and s[0] == "PUT" and s[1].startswith("/secrets/challenge-probe")
                 and s[2] == 200), None)
    assert i_ok is not None, f"the set was not retried with the token: {seen}"
    client.close()


def check_secrets(port: int, vault_uri: str, ca: str) -> None:
    from azure.core.exceptions import ResourceNotFoundError

    client = secret_client(vault_uri, credential(port, LAB_CLIENT, LAB_SECRET), ca)
    name = "db-password"

    step("set a secret and read the same value back")
    v1 = client.set_secret(name, "first-value")
    assert v1.value == "first-value", v1.value
    assert client.get_secret(name).value == "first-value"

    step("a second version: latest is new, the old one still reads by version")
    v2 = client.set_secret(name, "second-value")
    assert v2.properties.version != v1.properties.version, "set did not create a new version"
    assert client.get_secret(name).value == "second-value"
    assert client.get_secret(name, v1.properties.version).value == "first-value"
    assert client.get_secret(name, v2.properties.version).value == "second-value"

    step("list secrets, and list the versions of one")
    client.set_secret("api-key", "k")
    names = sorted(p.name for p in client.list_properties_of_secrets())
    assert "db-password" in names and "api-key" in names, names
    versions = {p.version for p in client.list_properties_of_secret_versions(name)}
    assert versions == {v1.properties.version, v2.properties.version}, versions

    step("update properties (enabled, tags, content type) and read them back")
    updated = client.update_secret_properties(
        name, v2.properties.version, enabled=True, tags={"env": "lab", "owner": "nimbus"},
        content_type="text/plain",
    )
    assert updated.tags == {"env": "lab", "owner": "nimbus"}, updated.tags
    got = client.get_secret(name)
    assert got.properties.tags == {"env": "lab", "owner": "nimbus"}, got.properties.tags
    assert got.properties.content_type == "text/plain", got.properties.content_type
    assert got.properties.enabled is True
    # Disabling the OLD version leaves the latest readable: properties are
    # per version, which is the point of having versions.
    client.update_secret_properties(name, v1.properties.version, enabled=False)
    olds = {p.version: p.enabled for p in client.list_properties_of_secret_versions(name)}
    assert olds == {v1.properties.version: False, v2.properties.version: True}, olds

    step("a missing secret is 404 SecretNotFound, as az reports it")
    err = expect_http_error(lambda: client.get_secret("no-such-secret"), 404, "SecretNotFound")
    assert isinstance(err, ResourceNotFoundError), type(err).__name__

    step("delete soft-deletes: gone from reads, present as a deleted secret")
    deleted = client.begin_delete_secret(name).result()
    assert deleted.name == name and deleted.recovery_id, deleted
    expect_http_error(lambda: client.get_secret(name), 404, "SecretNotFound")
    assert name not in [p.name for p in client.list_properties_of_secrets()]
    assert name in [d.name for d in client.list_deleted_secrets()]
    assert client.get_deleted_secret(name).name == name

    step("recover brings back every version")
    client.begin_recover_deleted_secret(name).result()
    assert client.get_secret(name).value == "second-value"
    assert client.get_secret(name, v1.properties.version).value == "first-value"

    step("delete again and purge: nothing left, deleted or not")
    client.begin_delete_secret(name).result()
    client.purge_deleted_secret(name)
    expect_http_error(lambda: client.get_deleted_secret(name), 404, "SecretNotFound")
    expect_http_error(lambda: client.get_secret(name), 404, "SecretNotFound")

    client.begin_delete_secret("api-key").result()
    client.purge_deleted_secret("api-key")
    client.close()


def check_credentials(port: int, vault_uri: str, ca: str) -> None:
    """What a WRONG credential does, measured against what `az` does.

    Nimbus verifies no client secret: tokens are unsigned JWTs whose claims
    are the identity (CLAUDE.md). So the lab client id with a wrong secret is
    NOT refused -- and `az login --service-principal` with a wrong password
    is not refused either, so the SDK and the CLI agree. Asserted, so that a
    future change that starts checking secrets has to update this on purpose.

    The credential Nimbus DOES tell apart is the identity: a client id with no
    role assignment, which under --enforce-iam is refused by the vault with
    Key Vault's own 403 Forbidden.
    """
    step("lab client id with a wrong secret: accepted, Nimbus checks no secrets")
    c = secret_client(vault_uri, credential(port, LAB_CLIENT, "not-the-secret"), ca)
    c.set_secret("cred-probe", "v")
    assert c.get_secret("cred-probe").value == "v"

    step("a principal with no role is refused: 403 Forbidden")
    bad = secret_client(vault_uri, credential(port, UNASSIGNED_CLIENT, LAB_SECRET), ca)
    try:
        err = expect_http_error(lambda: bad.get_secret("cred-probe"), 403, "Forbidden")
    except AssertionError as e:
        if "succeeded" in str(e):
            raise AssertionError(
                "an unassigned principal read a secret -- is Nimbus running with --enforce-iam?"
            ) from None
        raise
    assert UNASSIGNED_CLIENT in err.message and "getSecret" in err.message, err.message
    bad.close()

    c.begin_delete_secret("cred-probe").result()
    c.purge_deleted_secret("cred-probe")
    c.close()


def check_rotation(port: int, vault_uri: str, ca: str) -> None:
    """A key rotation policy, through `azure-keyvault-keys`' KeyClient.

    The same three calls an application or a platform team scripts: set a
    policy, read it back, rotate on demand. The automatic, trigger-driven
    rotation is the server's sweep and is pinned by Go tests that move the
    clock (internal/azure/keyvault/rotation_test.go) -- a harness cannot wait
    thirty days, and a policy with a one-second trigger is not one Azure
    would accept, so it is not faked here.
    """
    from azure.keyvault.keys import (
        KeyClient,
        KeyRotationLifetimeAction,
        KeyRotationPolicy,
        KeyRotationPolicyAction,
    )

    client = KeyClient(vault_url=vault_uri, credential=credential(port, LAB_CLIENT, LAB_SECRET),
                       connection_verify=ca)
    name = "rot-probe"
    first = client.create_ec_key(name, curve="P-256")

    step("set a rotation policy and read it back exactly")
    client.update_key_rotation_policy(
        name,
        KeyRotationPolicy(),
        lifetime_actions=[
            KeyRotationLifetimeAction(KeyRotationPolicyAction.rotate, time_after_create="P30D"),
            KeyRotationLifetimeAction(KeyRotationPolicyAction.notify, time_before_expiry="P5D"),
        ],
        expires_in="P60D",
    )
    got = client.get_key_rotation_policy(name)
    assert got.expires_in == "P60D", got.expires_in
    acts = sorted((str(a.action).lower(), a.time_after_create, a.time_before_expiry)
                  for a in got.lifetime_actions)
    assert acts == [("keyrotationpolicyaction.notify", None, "P5D"),
                    ("keyrotationpolicyaction.rotate", "P30D", None)] or \
        acts == [("notify", None, "P5D"), ("rotate", "P30D", None)], acts
    assert got.id and got.id.endswith(f"/keys/{name}/rotationpolicy"), got.id

    step("rotate: a new version becomes current, the policy's expiry applies")
    # Counted relative to now: a run that failed half way leaves rot-probe
    # behind, and creating it again is a new version, not a fresh key.
    before = len(list(client.list_properties_of_key_versions(name)))
    rotated = client.rotate_key(name)
    assert rotated.properties.version != first.properties.version, "rotate kept the old version"
    assert client.get_key(name).properties.version == rotated.properties.version, \
        "a read after rotate does not return the new version"
    exp, created = rotated.properties.expires_on, rotated.properties.created_on
    assert exp is not None and abs((exp - created).days - 60) <= 1, (created, exp)
    versions = list(client.list_properties_of_key_versions(name))
    assert len(versions) == before + 1, (before, len(versions))
    # The old version is still there and still usable by id.
    assert client.get_key(name, first.properties.version).key.kid == first.key.kid

    client.begin_delete_key(name).result()
    client.purge_deleted_key(name)
    client.close()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--vault", default="kvsdkcheck", help="vault name to create and use")
    ap.add_argument("--port", type=int, default=4701, help="Nimbus Azure port")
    ap.add_argument("--ui-port", type=int, default=4700, help="Nimbus visualizer port")
    args = ap.parse_args()

    ca = ca_path()
    if not os.path.exists(ca):
        print(f"FAIL: no CA at {ca}. Run `./bin/nimbus cert` first.", file=sys.stderr)
        return 1
    # Both the SDK transport (connection_verify) and MSAL's own requests
    # session have to trust the Nimbus CA. These REPLACE the trust store,
    # which is right here and only here: nothing this harness talks to is
    # anything but Nimbus.
    os.environ["SSL_CERT_FILE"] = ca
    os.environ["REQUESTS_CA_BUNDLE"] = ca
    ctx = ssl.create_default_context(cafile=ca)

    try:
        vault_uri = ensure_vault(args.port, args.vault, ctx)
    except urllib.error.URLError as err:
        print(f"FAIL: cannot reach Nimbus on port {args.port}: {err}", file=sys.stderr)
        print("Is `./bin/nimbus start --enforce-iam` running?", file=sys.stderr)
        return 1
    print(f"vault: {vault_uri}")

    checks = (
        ("CHALLENGE", lambda: check_challenge(args.port, args.ui_port, vault_uri, ca)),
        ("SECRETS", lambda: check_secrets(args.port, vault_uri, ca)),
        ("CREDENTIALS", lambda: check_credentials(args.port, vault_uri, ca)),
        ("ROTATION", lambda: check_rotation(args.port, vault_uri, ca)),
    )
    for label, fn in checks:
        print(label)
        try:
            fn()
        except AssertionError as err:
            print(f"FAIL ({label}): {err}", file=sys.stderr)
            return 1
        except Exception as err:  # noqa: BLE001 - report whatever the SDK raised
            print(f"FAIL ({label}): {type(err).__name__}: {err}", file=sys.stderr)
            return 1

    print("\nPASS: azure-keyvault-secrets and -keys work against Nimbus")
    return 0


if __name__ == "__main__":
    sys.exit(main())
