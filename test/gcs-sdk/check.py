"""Signed URLs, made by Google's own library and used against Nimbus.

The library signs version 2 unless it is told otherwise, and gcloud signs
version 4, so this is the only client here that makes a V2 URL. Every URL is
signed offline, for storage.googleapis.com; only the host is replaced.

    python check.py http://localhost:4703
"""
import base64
import datetime
import json
import sys
import tempfile
import urllib.error
import urllib.request

from google.cloud import storage

NIMBUS = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:4703"
PROJECT = "nimbus-local"
EMAIL = f"signer@{PROJECT}.iam.gserviceaccount.com"


def call(method, url, body=None, headers=None):
    data = json.dumps(body).encode() if isinstance(body, dict) else body
    head = {"Content-Type": "application/json"} if isinstance(body, dict) else {}
    req = urllib.request.Request(url, data=data, method=method, headers={**head, **(headers or {})})
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()


def expect(what, got, want, says=b""):
    status, body = got
    if status != want or says not in body:
        sys.exit(f"FAIL {what}: {status} {body[:400]!r}, expected {want} {says!r}")
    print(f"ok   {what}: {status}")


expect("a service account", call("POST", f"{NIMBUS}/v1/projects/{PROJECT}/serviceAccounts", {"accountId": "signer"}), 200)
_, key = call("POST", f"{NIMBUS}/v1/projects/{PROJECT}/serviceAccounts/{EMAIL}/keys", {})
with tempfile.NamedTemporaryFile("wb", suffix=".json", delete=False) as f:
    f.write(base64.b64decode(json.loads(key)["privateKeyData"]))
policy = {"bindings": [{"role": "roles/storage.objectAdmin", "members": [f"serviceAccount:{EMAIL}"]}]}
expect("a bucket", call("POST", f"{NIMBUS}/storage/v1/b?project={PROJECT}", {"name": "signed-urls"}), 200)
expect("a policy", call("PUT", f"{NIMBUS}/storage/v1/b/signed-urls/iam", policy), 200)

bucket = storage.Client.from_service_account_json(f.name).bucket("signed-urls")


def signed(name, minutes=5, **kw):
    url = bucket.blob(name).generate_signed_url(expiration=datetime.timedelta(minutes=minutes), **kw)
    return url.replace("https://storage.googleapis.com", NIMBUS)


for version in (None, "v2", "v4"):
    kw = {"version": version} if version else {}
    url = signed("a.txt", **kw)
    v2 = "GoogleAccessId=" in url
    if v2 != (version != "v4"):
        sys.exit(f"FAIL version {version} signed {url}")
    label = version or "the default (v2)"
    put = signed("a.txt", method="PUT", content_type="text/plain", **kw)
    text = f"written by {label}".encode()
    expect(f"{label}: a write", call("PUT", put, text, {"Content-Type": "text/plain"}), 200)
    expect(f"{label}: a read", call("GET", url), 200, text)
    expect(f"{label}: another object", call("GET", url.replace("a.txt", "b.txt")), 403)
    expect(f"{label}: another method", call("PUT", url, b"x"), 403)
    expect(f"{label}: another content type", call("PUT", put, b"x", {"Content-Type": "text/html"}), 403)
expect("an expired one", call("GET", signed("a.txt", minutes=-1)), 403, b"expired")
expect("after the refusals", call("GET", signed("a.txt")), 200, b"written by v4")
