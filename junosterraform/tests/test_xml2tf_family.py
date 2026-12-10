import json
from pathlib import Path
import subprocess
import sys

import pytest


CLI = Path(__file__).resolve().parents[1] / "jtaf-xml2tf"


def converted(tmp_path, flags, body):
    schema = tmp_path / "release.json"
    config = {"name": "configuration", "type": "container", "children": [
        {"name": "link-mode", "type": "leaf", "terraform-name": "link_mode", "terraform-kind": "leaf-list"},
        {"name": "link.mode", "type": "leaf", "terraform-name": "link_mode_leaf", "terraform-kind": "leaf"},
        {"name": "gate", "type": "leaf", "leaf-type": "empty", "terraform-name": "gate", "terraform-kind": "container"},
        {"name": "empty-flag", "type": "leaf", "leaf-type": "empty"},
        {"name": "groups", "type": "list", "children": [{"name": "name", "type": "leaf"}]},
        {"name": "system", "type": "container", "terraform-name": "system_container", "children": [
            {"name": "order", "type": "leaf-list", "terraform-name": "order_leaf_list"},
        ]},
    ]}
    schema.write_text(json.dumps({"root": {"name": "root", "children": [config]},
                                  "fingerprint": "family-es-1122334455667788"}))
    xml = tmp_path / "router.xml"
    xml.write_text('<?xml version="1.0"?><configuration xmlns="urn:junos">' + body + "</configuration>")
    return subprocess.run([sys.executable, CLI, flags, schema, "-t", "es", "-x", xml, "-d", tmp_path],
                          capture_output=True, text=True)


@pytest.mark.parametrize("flag", ["--family-schema", "-j"])
def test_exported_names_widened_shapes_and_string_lexemes(tmp_path, flag):
    result = converted(tmp_path, flag, """
        <link-mode>007</link-mode><link.mode>text</link.mode><gate/><empty-flag> </empty-flag>
        <groups><name>01</name></groups><groups><name>02</name></groups>
        <system><order>02</order><order>01</order></system>
    """)
    assert result.returncode == 0, result.stderr
    provider = (tmp_path / "providers.tf").read_text()
    assert 'source = "juniper/junos-es"' in provider
    assert 'schema_fingerprint = "family-es-1122334455667788"' in provider
    flat = " ".join((tmp_path / "router.tf").read_text().split())
    assert 'link_mode = [ "007" ]' in flat
    assert 'link_mode_leaf = "text"' in flat
    assert "gate = [ { } ]" in flat
    assert 'empty_flag = ""' in flat
    assert 'groups = [ { name = "01" }, { name = "02" } ]' in flat
    assert 'system_container = [ { order_leaf_list = [ "02", "01" ] } ]' in flat


@pytest.mark.parametrize("xml,error", [
    ("<link-mode>a</link-mode><link-mode>b</link-mode>", "repeated leaf"),
    ("<gate>not-empty</gate>", "expected an empty XML leaf"),
    ("<extra/>", "absent from the selected family release"),
])
def test_invalid_release_xml_does_not_emit_configuration(tmp_path, xml, error):
    result = converted(tmp_path, "--family-schema", xml)
    assert result.returncode != 0 and error in result.stderr
    assert not (tmp_path / "router.tf").exists()
