#!/usr/bin/env bash
# Create the venv if needed, then drive Nimbus's Key Vault with the real
# Azure SDK for Python.
#
#   ./bin/nimbus start --enforce-iam     # terminal 1
#   cd test/keyvault-sdk && ./run.sh     # terminal 2
set -euo pipefail
cd "$(dirname "$0")"

VENV="${VENV:-.venv}"

if [ ! -d "$VENV" ]; then
  echo "creating $VENV (needs the network once)"
  python3 -m venv "$VENV"
  "$VENV/bin/pip" install -q --disable-pip-version-check -r requirements.txt
fi

exec "$VENV/bin/python" check.py "$@"
