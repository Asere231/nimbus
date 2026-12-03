#!/usr/bin/env python3
"""Drive Nimbus's storage data plane with the real Azure SDKs for Python.

This is the counterpart to test/sdkcompat, which covers the ARM control plane
with go-azure-sdk. Here the point is a *different client stack*: these are the
same libraries the `az` CLI is built on, so they exercise the XML and OData
wire formats, Shared Key signing, and the blob/queue/table protocols the way a
real application would.

Usage:

    ./bin/nimbus start --persist          # terminal 1
    cd test/storage-sdk && ./run.sh       # terminal 2

run.sh creates the venv and passes the account through. To drive it directly:

    python3 check.py --account stnimbusdata [--port 4701]

The account must already exist; create one with Terraform
(examples/terraform/azure-storage) or `az storage account create`. The key is
read from the running server through ARM, so nothing is hard-coded here.
"""

import argparse
import json
import os
import ssl
import sys
import urllib.request

SUFFIX = "storage.nimbus.localhost"
SUBSCRIPTION = "00000000-0000-0000-0000-000000000000"


def ca_path() -> str:
    return os.path.join(os.path.expanduser("~"), ".nimbus", "certs", "nimbus-ca.pem")


def arm_get(url: str, ctx: ssl.SSLContext, method: str = "GET"):
    req = urllib.request.Request(url, method=method)
    with urllib.request.urlopen(req, context=ctx) as res:
        return json.load(res)


def account_key(port: int, account: str, ctx: ssl.SSLContext) -> str:
    """Find the account through ARM and ask for its key.

    Nimbus issues keys per account at creation, so they cannot be guessed --
    reading them back is exactly what a real deployment pipeline does.
    """
    base = f"https://localhost:{port}"
    listing = arm_get(
        f"{base}/subscriptions/{SUBSCRIPTION}/providers/Microsoft.Storage"
        f"/storageAccounts?api-version=2023-01-01",
        ctx,
    )
    for item in listing.get("value", []):
        if item["name"].lower() == account.lower():
            keys = arm_get(f"{base}{item['id']}/listKeys?api-version=2023-01-01", ctx, "POST")
            return keys["keys"][0]["value"]
    raise SystemExit(
        f"No storage account named {account!r}. Create one first, e.g. with\n"
        f"  cd examples/terraform/azure-storage && terraform apply"
    )


def step(name: str) -> None:
    print(f"  -> {name}", flush=True)


def check_blob(account: str, key: str, port: int, ca: str) -> None:
    from azure.storage.blob import BlobServiceClient

    endpoint = f"https://{account}.blob.{SUFFIX}:{port}"
    svc = BlobServiceClient(
        account_url=endpoint,
        credential={"account_name": account, "account_key": key},
        connection_verify=ca,
    )

    step("create container")
    name = "sdkcheck"
    if name in [c.name for c in svc.list_containers()]:
        svc.delete_container(name)
    container = svc.create_container(name)

    step("upload a small blob")
    container.upload_blob("hello.txt", b"hello nimbus", overwrite=True)

    step("upload 2 MB, which the SDK splits into blocks")
    big = os.urandom(2 * 1024 * 1024)
    container.upload_blob("big.bin", big, overwrite=True, max_concurrency=4)

    step("list blobs")
    listed = {b.name: b.size for b in container.list_blobs()}
    assert listed == {"hello.txt": 12, "big.bin": len(big)}, listed

    step("download and compare byte for byte")
    got = container.get_blob_client("big.bin").download_blob().readall()
    assert got == big, f"2 MB blob did not round-trip: {len(got)} bytes back"
    assert container.get_blob_client("hello.txt").download_blob().readall() == b"hello nimbus"

    step("read a byte range")
    part = container.get_blob_client("big.bin").download_blob(offset=100, length=50).readall()
    assert part == big[100:150], "range request returned the wrong bytes"

    step("set and read metadata")
    blob = container.get_blob_client("hello.txt")
    blob.set_blob_metadata({"owner": "nimbus", "kind": "greeting"})
    meta = blob.get_blob_properties().metadata
    assert meta.get("owner") == "nimbus" and meta.get("kind") == "greeting", meta

    step("list with a prefix and a delimiter")
    container.upload_blob("logs/a.txt", b"a", overwrite=True)
    container.upload_blob("logs/b.txt", b"b", overwrite=True)
    walked = list(container.walk_blobs(name_starts_with="logs/"))
    assert len(walked) == 2, [w.name for w in walked]

    step("delete a blob")
    blob.delete_blob()
    assert "hello.txt" not in [b.name for b in container.list_blobs()]

    step("wrong key is rejected")
    import base64

    bad = base64.b64encode(b"\x01" * 64).decode()
    bad_svc = BlobServiceClient(
        account_url=endpoint,
        credential={"account_name": account, "account_key": bad},
        connection_verify=ca,
    )
    try:
        list(bad_svc.list_containers())
    except Exception:
        pass  # expected
    else:
        raise AssertionError("a wrong account key was accepted")

    svc.delete_container(name)


class NimbusToken:
    """A TokenCredential that asks Nimbus's own token endpoint.

    It is the client-credentials flow azure-identity's ClientSecretCredential
    performs, written out with urllib so this harness needs no new
    dependency. The SDK's bearer-token policy is the real one either way --
    this only supplies what it calls get_token on. The credentials are Nimbus's
    lab placeholders, not secrets.
    """

    TENANT = "00000000-0000-0000-0000-000000000001"
    CLIENT = "00000000-0000-0000-0000-000000000002"

    def __init__(self, port: int, ctx: ssl.SSLContext):
        self.port, self.ctx = port, ctx

    def get_token(self, *scopes, **kwargs):
        from azure.core.credentials import AccessToken
        import urllib.parse

        body = urllib.parse.urlencode({
            "grant_type": "client_credentials", "client_id": self.CLIENT,
            "client_secret": "nimbus", "scope": " ".join(scopes),
        }).encode()
        req = urllib.request.Request(
            f"https://localhost:{self.port}/{self.TENANT}/oauth2/v2.0/token", data=body, method="POST")
        with urllib.request.urlopen(req, context=self.ctx) as res:
            tok = json.load(res)
        return AccessToken(tok["access_token"], int(tok["expires_on"]))


def token_oid(token: str) -> str:
    import base64

    payload = token.split(".")[1]
    return json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))["oid"]


def expect_refused(fn, code: str, what: str) -> None:
    from azure.core.exceptions import HttpResponseError

    try:
        fn()
    except HttpResponseError as err:
        got = getattr(err, "error_code", None) or ""
        assert got == code, f"{what}: refused with {got!r} ({err.status_code}), want {code}"
        return
    raise AssertionError(f"{what} was allowed")


def check_sas(account: str, key: str, port: int, ca: str) -> None:
    """Stored access policies and user delegation SAS, through the SDK.

    Every token here is generated by the SDK, client-side; Nimbus works out
    what it says from the signature. The negatives are asserted by error
    CODE, because a 403 for the wrong reason is how a check passes while the
    thing it is about is broken.
    """
    import datetime
    from azure.storage.blob import (AccessPolicy, BlobClient, BlobServiceClient,
                                    BlobSasPermissions, ContainerClient,
                                    ContainerSasPermissions, generate_blob_sas,
                                    generate_container_sas)

    endpoint = f"https://{account}.blob.{SUFFIX}:{port}"
    ctx = ssl.create_default_context(cafile=ca)
    svc = BlobServiceClient(account_url=endpoint,
                            credential={"account_name": account, "account_key": key},
                            connection_verify=ca)
    name = "sascheck"
    if name in [c.name for c in svc.list_containers()]:
        svc.delete_container(name)
    container = svc.create_container(name)
    container.upload_blob("hello.txt", b"hello sas", overwrite=True)
    now = datetime.datetime.now(datetime.timezone.utc)

    step("set a stored access policy and public access in one call")
    container.set_container_access_policy(
        signed_identifiers={"readers": AccessPolicy(
            permission=ContainerSasPermissions(read=True, list=True),
            start=now - datetime.timedelta(minutes=5), expiry=now + datetime.timedelta(hours=1))},
        public_access="blob")
    acl = container.get_container_access_policy()
    assert acl["public_access"] == "blob", acl
    ids = {i.id: i.access_policy.permission for i in acl["signed_identifiers"]}
    assert ids == {"readers": "rl"}, ids

    step("public access decides: an anonymous read works")
    anon = urllib.request.urlopen(f"{endpoint}/{name}/hello.txt", context=ctx).read()
    assert anon == b"hello sas", anon

    step("a SAS naming the policy reads, and cannot write")
    sas = generate_container_sas(account, name, account_key=key, policy_id="readers")
    via = ContainerClient(endpoint, name, credential=sas, connection_verify=ca)
    assert via.get_blob_client("hello.txt").download_blob().readall() == b"hello sas"
    expect_refused(lambda: via.upload_blob("x.txt", b"x"), "AuthorizationPermissionMismatch",
                   "a write through a read-only stored policy")

    step("setting the ACL with nothing in it revokes the policy and makes the container private")
    container.set_container_access_policy(signed_identifiers={})
    acl = container.get_container_access_policy()
    assert acl["public_access"] is None and acl["signed_identifiers"] == [], acl
    expect_refused(lambda: via.get_blob_client("hello.txt").download_blob().readall(),
                   "AuthenticationFailed", "a SAS whose stored policy was deleted")
    try:
        urllib.request.urlopen(f"{endpoint}/{name}/hello.txt", context=ctx)
    except urllib.error.HTTPError as err:
        assert err.code == 404, err.code
    else:
        raise AssertionError("an anonymous read of a now-private container worked")

    step("a user delegation key is issued to the token's principal")
    cred = NimbusToken(port, ctx)
    oauth = BlobServiceClient(account_url=endpoint, credential=cred, connection_verify=ca)
    udk = oauth.get_user_delegation_key(now - datetime.timedelta(minutes=5), now + datetime.timedelta(hours=2))
    oid = token_oid(cred.get_token("https://storage.azure.com/.default").token)
    assert udk.signed_oid == oid and udk.signed_service == "b", (udk.signed_oid, oid)

    step("a user delegation SAS reads, and cannot write")
    ud = generate_blob_sas(account, name, "hello.txt", user_delegation_key=udk,
                           permission=BlobSasPermissions(read=True),
                           expiry=now + datetime.timedelta(hours=1))
    blob = BlobClient(endpoint, name, "hello.txt", credential=ud, connection_verify=ca)
    assert blob.download_blob().readall() == b"hello sas"
    expect_refused(lambda: blob.upload_blob(b"y", overwrite=True), "AuthorizationPermissionMismatch",
                   "a write through a read-only user delegation SAS")

    step("the key cannot sign for another principal")
    udk.signed_oid = "bbbbbbbb-1111-2222-3333-444444444444"
    forged = generate_blob_sas(account, name, "hello.txt", user_delegation_key=udk,
                               permission=BlobSasPermissions(read=True),
                               expiry=now + datetime.timedelta(hours=1))
    expect_refused(lambda: BlobClient(endpoint, name, "hello.txt", credential=forged,
                                      connection_verify=ca).download_blob().readall(),
                   "AuthenticationFailed", "a user delegation SAS claiming another principal")

    step("an account key cannot mint a user delegation key")
    expect_refused(lambda: svc.get_user_delegation_key(now, now + datetime.timedelta(hours=1)),
                   "AuthenticationFailed", "Get User Delegation Key with Shared Key")

    svc.delete_container(name)


def check_snapshots(account: str, key: str, port: int, ca: str) -> None:
    """Snapshots, and restoring one with Copy Blob.

    The restore is the reason Copy Blob exists in Nimbus at all: before it,
    start_copy_from_url answered 201 and left the destination EMPTY.
    """
    from azure.core.exceptions import HttpResponseError
    from azure.storage.blob import BlobServiceClient

    endpoint = f"https://{account}.blob.{SUFFIX}:{port}"
    svc = BlobServiceClient(account_url=endpoint,
                            credential={"account_name": account, "account_key": key},
                            connection_verify=ca)
    name = "snapcheck"
    if name in [c.name for c in svc.list_containers()]:
        svc.delete_container(name)  # takes any snapshots with it
    container = svc.create_container(name)
    blob = container.get_blob_client("doc.txt")
    blob.upload_blob(b"good version", overwrite=True, metadata={"v": "1"})

    step("create_snapshot returns a seven-digit UTC timestamp")
    snap = blob.create_snapshot()
    ts = snap["snapshot"]
    assert len(ts) == 28 and ts.endswith("Z") and ts[19] == "." and len(ts.split(".")[1]) == 8, ts

    step("overwrite the base; the snapshot keeps the old bytes and metadata")
    blob.upload_blob(b"BROKEN", overwrite=True, metadata={"v": "2"})
    snap_client = container.get_blob_client("doc.txt", snapshot=ts)
    assert snap_client.download_blob().readall() == b"good version"
    assert snap_client.get_blob_properties().metadata == {"v": "1"}

    step("list_blobs(include=['snapshots']) lists the snapshot before the base")
    listed = [(b.name, b.snapshot, b.size) for b in container.list_blobs(include=["snapshots"])]
    assert listed == [("doc.txt", ts, 12), ("doc.txt", None, 6)], listed
    assert [b.snapshot for b in container.list_blobs()] == [None]

    step("a snapshot is read-only")
    try:
        snap_client.set_blob_metadata({"x": "y"})
        raise AssertionError("a write to a snapshot was allowed")
    except HttpResponseError as err:
        assert err.status_code == 400, err.status_code

    step("deleting a blob with snapshots needs delete_snapshots")
    expect_refused(blob.delete_blob, "SnapshotsPresent", "delete with snapshots present")

    step("restore: start_copy_from_url(snapshot url) brings the snapshot's bytes back")
    copy = blob.start_copy_from_url(snap_client.url)
    assert copy["copy_status"] == "success", copy
    assert blob.download_blob().readall() == b"good version"
    assert blob.get_blob_properties().metadata == {"v": "1"}
    assert blob.get_blob_properties().copy.status == "success"
    assert snap_client.download_blob().readall() == b"good version", "the snapshot did not survive"

    step("a copy from a missing source is refused and touches nothing")
    before = blob.get_blob_properties().etag
    expect_refused(lambda: blob.start_copy_from_url(f"{endpoint}/{name}/missing.txt"),
                   "CannotVerifyCopySource", "copy from a missing source")
    assert blob.get_blob_properties().etag == before
    assert blob.download_blob().readall() == b"good version"

    step("delete one snapshot, then delete_snapshots='only' keeps the base")
    second = blob.create_snapshot()["snapshot"]
    snap_client.delete_blob()
    assert [b.snapshot for b in container.list_blobs(include=["snapshots"])] == [second, None]
    blob.delete_blob(delete_snapshots="only")
    assert [b.snapshot for b in container.list_blobs(include=["snapshots"])] == [None]
    assert blob.download_blob().readall() == b"good version"

    step("an ordinary upload still stores its bytes")
    plain = container.get_blob_client("plain.txt")
    plain.upload_blob(b"plain bytes", overwrite=True)
    assert plain.download_blob().readall() == b"plain bytes"

    step("delete_snapshots='include' takes the blob and its snapshots")
    blob.create_snapshot()
    blob.delete_blob(delete_snapshots="include")
    assert [b.name for b in container.list_blobs(include=["snapshots"])] == ["plain.txt"]


def check_queue(account: str, key: str, port: int, ca: str) -> None:
    from azure.storage.queue import QueueServiceClient

    svc = QueueServiceClient(
        account_url=f"https://{account}.queue.{SUFFIX}:{port}",
        credential={"account_name": account, "account_key": key},
        connection_verify=ca,
    )
    name = "sdkcheck"
    if name in [q.name for q in svc.list_queues()]:
        svc.delete_queue(name)

    step("create queue and send messages")
    q = svc.create_queue(name)
    q.send_message("job-1")
    q.send_message("job-2")

    step("peek does not consume")
    assert [m.content for m in q.peek_messages(max_messages=5)] == ["job-1", "job-2"]
    assert len(list(q.receive_messages(messages_per_page=5))) == 2

    step("received messages are hidden until the visibility timeout lapses")
    assert list(q.receive_messages()) == []

    step("delete a message with its pop receipt")
    q.send_message("job-3")
    msg = next(iter(q.receive_messages()))
    q.delete_message(msg)

    svc.delete_queue(name)


def check_table(account: str, key: str, port: int, ca: str) -> None:
    from azure.core.credentials import AzureNamedKeyCredential
    from azure.data.tables import TableServiceClient

    svc = TableServiceClient(
        endpoint=f"https://{account}.table.{SUFFIX}:{port}",
        credential=AzureNamedKeyCredential(account, key),
        connection_verify=ca,
    )
    name = "sdkcheck"
    if name in [t.name for t in svc.list_tables()]:
        svc.delete_table(name)

    step("create table and insert entities")
    t = svc.create_table(name)
    t.create_entity({"PartitionKey": "eng", "RowKey": "ada", "role": "cto", "level": 5})
    t.create_entity({"PartitionKey": "eng", "RowKey": "bob", "role": "dev", "level": 3})
    t.create_entity({"PartitionKey": "ops", "RowKey": "cat", "role": "dev", "level": 3})

    step("query with an OData filter")
    rows = list(t.query_entities("PartitionKey eq 'eng' and role eq 'dev'"))
    assert [(r["PartitionKey"], r["RowKey"]) for r in rows] == [("eng", "bob")], rows

    step("merge leaves unnamed properties alone")
    t.upsert_entity({"PartitionKey": "eng", "RowKey": "ada", "role": "ceo"}, mode="merge")
    e = t.get_entity("eng", "ada")
    assert e["role"] == "ceo" and e["level"] == 5, dict(e)

    step("delete an entity")
    t.delete_entity("eng", "bob")
    assert len(list(t.list_entities())) == 2

    svc.delete_table(name)


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--account", required=True, help="storage account name")
    ap.add_argument("--port", type=int, default=4701, help="Nimbus Azure port")
    args = ap.parse_args()

    ca = ca_path()
    if not os.path.exists(ca):
        print(f"FAIL: no CA at {ca}. Run `./bin/nimbus cert` first.", file=sys.stderr)
        return 1
    # Trust the Nimbus CA explicitly, so this works whether or not it has been
    # installed in the OS trust store.
    os.environ["SSL_CERT_FILE"] = ca
    ctx = ssl.create_default_context(cafile=ca)

    try:
        key = account_key(args.port, args.account, ctx)
    except urllib.error.URLError as err:
        print(f"FAIL: cannot reach Nimbus on port {args.port}: {err}", file=sys.stderr)
        print("Is `./bin/nimbus start` running?", file=sys.stderr)
        return 1

    for label, fn in (("BLOB", check_blob), ("SAS", check_sas),
                      ("SNAPSHOTS", check_snapshots),
                      ("QUEUE", check_queue), ("TABLE", check_table)):
        print(f"{label}")
        try:
            fn(args.account, key, args.port, ca)
        except AssertionError as err:
            print(f"FAIL ({label}): {err}", file=sys.stderr)
            return 1
        except Exception as err:  # noqa: BLE001 - report whatever the SDK raised
            print(f"FAIL ({label}): {type(err).__name__}: {err}", file=sys.stderr)
            return 1

    print("\nPASS: the Azure SDKs for Python work against Nimbus")
    return 0


if __name__ == "__main__":
    sys.exit(main())
