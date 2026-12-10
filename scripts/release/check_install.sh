#!/usr/bin/env bash
# Offline installation check for a native-platform candidate. No plan or apply.
set -euo pipefail
dist=$(cd "$1" && pwd)
mkdir "$2"
cd "$2"
(cd "$dist" && shasum -a 256 -c SHA256SUMS)
python3 - "$dist" <<'PY'
import json
import sys
from pathlib import Path

dist = Path(sys.argv[1])
coverage = json.loads((dist / "coverage.json").read_text())
name = "junos-" + coverage["family"]
Path("terraform.rc").write_text(
    "provider_installation {\n  filesystem_mirror {\n    path = "
    + json.dumps(str(dist / "mirror")) + "\n  }\n}\n")
Path("main.tf.json").write_text(json.dumps({"terraform": {"required_providers": {
    name: {"source": "juniper/" + name, "version": "= " + coverage["version"]},
}}}))
PY
unset TF_PLUGIN_CACHE_DIR
export TF_CLI_CONFIG_FILE="$PWD/terraform.rc" TF_DATA_DIR="$PWD/.terraform" TF_IN_AUTOMATION=1 CHECKPOINT_DISABLE=1
terraform init -backend=false -input=false
if [[ "$(uname -s)" == Linux && -x /usr/bin/time ]]; then
    /usr/bin/time -f 'offline providers schema: %e seconds, %M KiB peak RSS' \
        terraform providers schema -json > /dev/null
else
    terraform providers schema -json > /dev/null
fi
terraform validate
