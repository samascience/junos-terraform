# Install a family candidate without contacting a registry or device

Extract **one** family artifact. `coverage.json` names the family, exact modeled
bases, platform, candidate version, input source and gaps. Only use the mirror
package on its stated OS/architecture. Manifest/fixture builds are **not**
full family models. These are unsigned candidates, not public Registry releases.
`QUALIFICATION.md` explains what the support matrix proves and lists the
remaining hardware checks.

1. From the extracted directory, run `sha256sum -c SHA256SUMS` (on macOS:
   `shasum -a 256 -c SHA256SUMS`). Obtain the artifact from a trusted CI run;
   self-contained checksums detect corruption, not an untrusted publisher.
2. Create a **new, empty** Terraform directory. Create `terraform.rc` there:

   ```hcl
   provider_installation {
     filesystem_mirror {
       path = "/absolute/path/to/extracted/mirror"
     }
   }
   ```

3. Create `main.tf` in the same directory; substitute the family and version
   from `coverage.json`:

   ```hcl
   terraform {
     required_providers {
       junos-es = {
         source  = "juniper/junos-es"
         version = "= 0.1.0"
       }
     }
   }
   ```

4. Without a `dev_overrides`, direct install fallback or existing plugin cache:

   ```sh
   unset TF_PLUGIN_CACHE_DIR
   export TF_CLI_CONFIG_FILE="$PWD/terraform.rc"
   terraform init -backend=false -input=false
   terraform providers schema -json > /dev/null
   terraform validate
   ```

The binary embeds the catalog and registry bindings. No runtime YANG/JSON
files or credentials are required for these checks. Do **not** run apply as an
installation check.

**Before using a device:** full pinned candidates include configuration groups
and use native Junos choice XML. The device must **not** have
`system services netconf yang-compliant` enabled. The provider does not
detect or change that setting. For a different wire format, build a matching
custom provider instead.

Each configured provider alias reads its own device's family and release.
Build and service suffixes do not change the base. If the exact base is not
modeled, Terraform warns with the device and nearest earlier modeled release.
A mismatched or ambiguous family, unreadable release, or release older than
all the models is an error; no configuration is sent. Attributes may appear
in the offline schema but be unavailable on that device: the plan identifies
them by path. Re-plan after a software change rather than reusing a saved plan.

**Convert configuration offline:** check out the generator commit from
`coverage.json`, install its Python tooling (`python -m pip install .`) and use
the recorded family and an **exact** modeled release:

```sh
(cd terraform_provider && go run ./cmd/compileschema export \
    /path/to/extracted/catalog.bin.gz 25.2R1 /path/to/es-release.json.gz)
jtaf-xml2tf --family-schema /path/to/es-release.json.gz \
    -t es -x router.xml -d generated
```

The converter keeps groups, emits `juniper/junos-es` and uses the catalog's
public attribute kinds/names, even when they differ from the release's XML
kind/name. An XML path outside the selected projection is an error, not
silently skipped configuration. The `schema_fingerprint` ties the HCL to the catalog. Keep subsequent
generator builds, mirror versions and `.terraform.lock.hcl` in sync; never
silently replace an installed version with a different binary.
