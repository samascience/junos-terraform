"""Materialize the common Go source tree for single-release and family builds."""

from pathlib import Path
import shutil
from importlib.resources import as_file, files


def rewrite_import_prefixes(go_dir, old_prefix, new_prefix):
    for path in Path(go_dir).rglob("*.go"):
        content = path.read_text()
        updated = content.replace(f'"{old_prefix}/', f'"{new_prefix}/')
        if updated != content:
            path.write_text(updated)


def ensure_go_module_name(go_mod_path, module_name):
    path = Path(go_mod_path)
    lines = path.read_text().splitlines(keepends=True)
    for i, line in enumerate(lines):
        if line.startswith("module "):
            lines[i] = f"module {module_name}\n"
            break
    path.write_text("".join(lines))


def write_provider_sources(destination, device_type):
    """Create a fresh module. The caller supplies its compiled schema.bin.gz."""
    destination = Path(destination)
    module = f"terraform-provider-junos-{device_type}"
    with as_file(files("terraform_provider").joinpath("__init__.py")) as init:
        source = init.parent

        def ignore(directory, entries):
            ignored = {e for e in entries if e.endswith("_test.go") or e == "testdata"}
            if Path(directory) == source:
                ignored.update(e for e in entries if e.endswith(".go") or e in {
                    "terraform_provider", "__init__.py", "__pycache__", "tools",
                    "coverage.html", "coverage.out",
                })
            return ignored

        shutil.copytree(source, destination, ignore=ignore)

    ensure_go_module_name(destination / "go.mod", module)
    rewrite_import_prefixes(destination, "terraform_provider", module)
    (destination / "main.go").write_text(f'''package main

import (
    "flag"
    "log"

    "{module}/generic"
)

func main() {{
    debug := flag.Bool("debug", false, "set to true to run the provider with support for debuggers like delve")
    flag.Parse()
    const name = "junos-{device_type}"
    if err := generic.Serve("registry.terraform.io/juniper/"+name, name, embeddedSchema, *debug); err != nil {{
        log.Fatal(err)
    }}
}}
'''.replace("    ", "\t"))


def write_schema_embed(destination, device_type, fingerprint):
    (Path(destination) / "embed_schema.go").write_text(f'''package main

import (
\t_ "embed"

\t"terraform-provider-junos-{device_type}/generic"
)

//go:embed schema.bin.gz
var embeddedSchema []byte

func init() {{
\tgeneric.SchemaFingerprint = "{fingerprint}"
}}
''')
