#!/usr/bin/env bash
# What Terraform cannot show: a real client authenticating with the key,
# and the policy still deciding.
#
# Run after `terraform apply`. Needs the `gcloud` CLI. Nothing here
# reaches the internet: the key file names Nimbus as its token endpoint,
# so the whole OAuth exchange is local.
set -euo pipefail

KEY=$PWD/nimbus-key.json
ENDPOINT=${NIMBUS_GCP_ENDPOINT:-http://localhost:4703}
SA=$(terraform output -raw service_account)

# A THROWAWAY gcloud configuration. Without this, activating the service
# account writes a credential into the real ~/.config/gcloud and leaves it
# there -- which is somebody's actual machine.
export CLOUDSDK_CONFIG=$PWD/.gcloud
rm -rf "$CLOUDSDK_CONFIG"
trap 'rm -rf "$CLOUDSDK_CONFIG"' EXIT

echo "== 1. the key file names Nimbus as its token endpoint =="
python3 - "$KEY" <<'PY'
import json, sys
kf = json.load(open(sys.argv[1]))
print(f"   client_email  {kf['client_email']}")
print(f"   token_uri     {kf['token_uri']}")
print("   (there is no oauth2 endpoint override in the provider: the")
print("    credential names its own endpoint, and google-auth requires it)")
PY

echo
echo "== 2. gcloud activates it, and gets a token from Nimbus =="
gcloud auth activate-service-account --key-file="$KEY" 2>&1 | tail -1
gcloud config set api_endpoint_overrides/compute "$ENDPOINT/compute/v1/" >/dev/null 2>&1
gcloud config set core/project nimbus-local >/dev/null 2>&1
# The token is opaque -- `ya29.` and nothing readable -- as Google's is.
echo "   token         $(gcloud auth print-access-token | cut -c1-18)..."

echo
echo "== 3. the token works, within the role it was granted =="
echo "-- compute.viewer may LIST:"
gcloud compute networks list
echo
echo "-- and may not CREATE:"
# Captured rather than piped. `cmd | grep | head` under `set -o pipefail`
# reports failure whenever head exits first and grep dies of SIGPIPE --
# the same trap `yes n | cmd` sets, which cost this project a CI step once
# already. Note too that `grep -m1` needs no `head` at all.
refusal=$(gcloud compute networks create should-be-refused \
  --subnet-mode=custom 2>&1 || true)
if ! printf '%s' "$refusal" | grep -qi denied; then
  echo "   *** the network was CREATED -- enforcement is not on ***"
  echo "   start Nimbus with --enforce-iam"
  exit 1
fi
# The refusal names the permission and the service account, which are the
# two things somebody has to know to fix it.
printf '%s\n' "$refusal" | grep -i -m1 denied

echo
echo "== 4. and a key Nimbus did NOT issue is refused =="
# Same account, same key id, a private key minted here. Only the signature
# can tell these apart, which is the whole point of the milestone.
FORGED=$PWD/.forged-key.json
trap 'rm -rf "$CLOUDSDK_CONFIG" "$FORGED"' EXIT
python3 - "$KEY" "$FORGED" <<'PY'
import json, subprocess, sys
kf = json.load(open(sys.argv[1]))
kf["private_key"] = subprocess.run(
    ["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048"],
    capture_output=True, check=True).stdout.decode()
json.dump(kf, open(sys.argv[2], "w"))
PY
export CLOUDSDK_CONFIG=$PWD/.gcloud-forged
rm -rf "$CLOUDSDK_CONFIG"
trap 'rm -rf "$PWD/.gcloud" "$CLOUDSDK_CONFIG" "$FORGED"' EXIT
forged_out=$(gcloud auth activate-service-account --key-file="$FORGED" 2>&1 || true)
if printf '%s' "$forged_out" | grep -q "Activated service account"; then
  echo "   *** the forged key was ACCEPTED ***"
  exit 1
fi
printf '%s\n' "$forged_out" | grep -o -m1 "invalid_grant[^']*"

echo
echo "all four hold."
