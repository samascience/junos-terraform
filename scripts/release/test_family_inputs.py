import pytest

from family_inputs import inventory


def test_family_inputs_distinguish_identity_flavor_and_layout():
    rows = list(inventory([
        "14.2/configuration.yang",
        "17.2/17.2R1/junos-es/configuration.yang",
        "22.4/22.4R1/junos/conf/junos-conf-root.yang",
        "24.2/24.2R1.17/native/conf-and-rpcs/junos-es/conf/models/es.yang",
        "24.2/24.2R1-EVO/native/conf-and-rpcs/conf/models/evo.yang",
        "24.2/24.2R1.17/openconfig/conf/models/not-native.yang",
    ]))
    by_root = {row[0]: row[1:] for row in rows}
    assert by_root["14.2"] == ["unknown", *(["unattributed"] * 5), "-"]
    assert by_root["17.2/17.2R1"][2] == "junos-es/configuration.yang"
    assert by_root["22.4/22.4R1"][1:3] == ["junos/conf", "missing"]
    assert by_root["24.2/24.2R1.17"] == [
        "24.2R1", "missing", "native/conf-and-rpcs/junos-es/conf/models",
        "missing", "missing", "missing", "-",
    ]
    assert by_root["24.2/24.2R1-EVO"] == [
        "24.2R1", "-", "-", "-", "-", "-", "native/conf-and-rpcs/conf/models",
    ]


def test_dont_choose_an_ambiguous_source_or_ignore_new_layout_silently():
    with pytest.raises(ValueError, match="ambiguous"):
        list(inventory([
            "24.2/24.2R1/junos-es/conf/top.yang",
            "24.2/24.2R1/native/conf-and-rpcs/junos-es/conf/models/top.yang",
        ]))
    with pytest.raises(ValueError, match="unrecognized release"):
        list(inventory(["24.2/24.2R1-unrecognized/native/conf.yang"]))
