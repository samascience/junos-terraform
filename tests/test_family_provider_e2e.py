"""Install one local candidate, then plan and apply to two different mock releases."""

import contextlib
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import time
import xml.etree.ElementTree as ET

import pytest


ROOT = Path(__file__).resolve().parents[1]


def run(cmd, cwd, env, code=0):
    p = subprocess.run(cmd, cwd=cwd, env=env, stdout=subprocess.PIPE,
                       stderr=subprocess.STDOUT, text=True, timeout=300)
    assert p.returncode == code, p.stdout
    return p.stdout


def upgrade_candidate(tmp_path, inputs, candidate, env):
    models = json.loads(inputs.read_text())
    old = json.loads(Path(models[0]["schema"]).read_text())
    config = old["root"]["children"][0]
    vlan = next(n for n in config["children"] if n["name"] == "vlans")["children"][0]
    flag = next(n for n in vlan["children"] if n["name"] == "no-local-switching")
    # A hypothetical later change must not turn a published scalar into a list.
    flag.update({"type": "leaf-list", "leaf-type": "string"})
    synthetic = tmp_path / "next-model.json"
    synthetic.write_text(json.dumps({"root": old["root"]}))
    models.append({"release": "26.1R1", "schema": str(synthetic)})
    inputs.write_text(json.dumps(models))
    upgraded = tmp_path / "upgraded"
    run([sys.executable, "scripts/release/build_family.py", "es", "--version", "0.1.1",
         "--manifest", str(inputs), "--registry", str(candidate / "dist/es.json.gz"),
         "--output", str(upgraded)], ROOT, env)
    return upgraded


@contextlib.contextmanager
def listeners(ports, directory, specs):
    log = directory / "mock.log"
    dump = directory / "state.json"
    args = [sys.executable, str(ROOT / "netconf_mock/netconf_mock_server.py"), "--state-dump", str(dump)]
    for spec, port in zip(specs, ports):
        name, family, release = spec.split(":")
        args.extend(["--device", f"{name}:{port}:{family}:{release}"])
    with log.open("w") as output:
        p = subprocess.Popen(args, stdout=output, stderr=subprocess.STDOUT)
        try:
            for port in ports:
                deadline = time.monotonic() + 15
                while True:
                    try:
                        with socket.create_connection(("127.0.0.1", port), timeout=.5):
                            break
                    except OSError:
                        if p.poll() is not None or time.monotonic() > deadline:
                            pytest.fail("mock startup failed: " + log.read_text())
                        time.sleep(.1)
            yield
        finally:
            p.terminate()
            try:
                p.wait(timeout=10)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()


@pytest.mark.skipif(os.environ.get("JTAF_FAMILY_E2E") != "1", reason="requires Terraform, Go, and the NETCONF mock")
def test_family_provider_lifecycle(tmp_path):
    fixture = ROOT / "terraform_provider/patch/testdata/releases"
    inputs = tmp_path / "inputs.json"
    inputs.write_text(json.dumps([
        {"release": r, "schema": str(fixture / f"es-{r}.json")} for r in ("25.2R1", "25.4R1")
    ]))
    env = {**os.environ, "CHECKPOINT_DISABLE": "1", "TF_IN_AUTOMATION": "1"}
    candidate = tmp_path / "candidate"
    run([sys.executable, "scripts/release/build_family.py", "es",
         "--manifest", str(inputs), "--registry", "scripts/release/fixtures/es-registry.json",
         "--output", str(candidate)], ROOT, env)
    tf = tmp_path / "tf"
    tf.mkdir()
    rc = tmp_path / "terraformrc"

    def install_from(package):
        rc.write_text("provider_installation {\n  filesystem_mirror {\n    path = "
                      + json.dumps(str(package / "dist/mirror")) + "\n  }\n}\n")

    install_from(candidate)
    env["TF_CLI_CONFIG_FILE"] = str(rc)
    with contextlib.ExitStack() as stack:
        sockets = [stack.enter_context(socket.socket()) for _ in range(4)]
        for sock in sockets:
            sock.bind(("127.0.0.1", 0))
        ports = [sock.getsockname()[1] for sock in sockets]

    providers = [{"alias": alias, "host": "127.0.0.1", "port": port, "username": "ci-user", "password": "ci-password"}
                 for alias, port in zip(("old", "new"), ports)]
    old_vlan = {"name": "blue", "no_local_switching": "",
                "forwarding_options": [{"dhcp_relay": [{"arp_inspection": ""}]}]}
    new_vlan = {"name": "green", "activate_on_local_ports": ""}
    resources = {alias: {"provider": f"junos-es.{alias}", "resource_name": alias, "vlans": [{"vlan": [vlan]}]}
                 for alias, vlan in (("old", old_vlan), ("new", new_vlan))}
    config = {"terraform": {"required_providers": {"junos-es": {"source": "juniper/junos-es", "version": "0.1.0"}}},
              "provider": {"junos-es": providers}, "resource": {"terraform-provider-junos-es": resources}}

    def save():
        (tf / "main.tf.json").write_text(json.dumps(config))

    def terraform(*args, code=0):
        return run(["terraform", *args], tf, env, code)

    save()
    terraform("init", "-no-color", "-input=false")
    terraform("validate", "-no-color")  # no device is listening yet
    with listeners(ports, tmp_path, ("old:es:25.2R1-S2.4", "new:es:25.4R2", "wrong:mx:25.4R1", "early:es:24.4R1")):
        for port, expected in ((ports[2], "mx"), (ports[3], "24.4R1")):
            providers[0]["port"] = port
            save()
            assert expected in terraform("plan", "-no-color", "-input=false", code=1)
        providers[0]["port"] = ports[0]
        old_vlan["activate_on_local_ports"] = ""
        save()
        invalid = terraform("plan", "-no-color", "-input=false", code=1)
        assert "activate_on_local_ports" in invalid and "25.2R1" in invalid
        del old_vlan["activate_on_local_ports"]
        save()
        planned = terraform("plan", "-no-color", "-input=false", "-out=first.plan")
        assert "deprecat" in planned.lower() and "dhcp_relay" in planned
        assert "25.4R2" in planned and "25.4R1" in planned
        terraform("apply", "-no-color", "-input=false", "first.plan")
        terraform("plan", "-no-color", "-detailed-exitcode")
        new_vlan["name"] = "gold"
        save()
        terraform("plan", "-no-color", "-detailed-exitcode", "-out=update.plan", code=2)
        terraform("apply", "-no-color", "-input=false", "update.plan")
        terraform("plan", "-no-color", "-detailed-exitcode")

        install_from(upgrade_candidate(tmp_path, inputs, candidate, env))
        config["terraform"]["required_providers"]["junos-es"]["version"] = "0.1.1"
        save()
        terraform("init", "-upgrade", "-no-color", "-input=false")
        # Refresh an existing state file and plan the original HCL with the
        # new binary; null, empty string and a one-element list are distinct.
        terraform("apply", "-refresh-only", "-no-color", "-input=false", "-auto-approve")
        terraform("plan", "-no-color", "-detailed-exitcode")
        observed = json.loads(terraform("show", "-json"))["values"]["root_module"]["resources"]
        old_state = next(r["values"] for r in observed if r["name"] == "old")
        entry = old_state["vlans"][0]["vlan"][0]
        assert entry["no_local_switching"] == "" and entry["no_local_switching_leaf_list"] is None
        terraform("destroy", "-no-color", "-input=false", "-auto-approve")

    state = json.loads((tmp_path / "state.json").read_text())
    for name in ("wrong", "early"):
        wire = "".join(state[name]["rpc_log"])
        assert not any(tag in wire for tag in ("<commit", "<edit-config", "<load-configuration"))
        assert not state[name]["running_config"]
    for alias, required, forbidden in (
        ("old", "no-local-switching", "activate-on-local-ports"),
        ("new", "activate-on-local-ports", "no-local-switching"),
    ):
        writes = [rpc for rpc in state[alias]["rpc_log"] if "<edit-config" in rpc or "<load-configuration" in rpc]
        assert any("<" + required in rpc for rpc in writes)
        assert all("<" + forbidden not in rpc for rpc in writes)
        running = state[alias]["running_config"]
        if running:
            assert ET.fromstring(running).find(".//vlan") is None


@pytest.mark.skipif(not os.environ.get("JTAF_CANDIDATE_DIST"), reason="requires a staged full-family candidate")
def test_staged_candidate_lifecycle(tmp_path):
    dist = Path(os.environ["JTAF_CANDIDATE_DIST"]).resolve()
    coverage = json.loads((dist / "coverage.json").read_text())
    family = coverage["family"]
    release = coverage["compile_metrics"]["single_release"]["release"]
    provider = f"junos-{family}"
    tf = tmp_path / "install"
    env = {**os.environ, "CHECKPOINT_DISABLE": "1", "TF_IN_AUTOMATION": "1"}
    env.pop("TF_PLUGIN_CACHE_DIR", None)
    env["TF_DATA_DIR"] = str(tf / ".terraform")
    env["TF_CLI_CONFIG_FILE"] = str(tf / "terraform.rc")
    run(["bash", ROOT / "scripts/release/check_install.sh", dist, tf], ROOT, env)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    (tf / "resource.tf.json").write_text(json.dumps({
        "provider": {provider: {"host": "127.0.0.1", "port": port, "username": "ci-user", "password": "ci-password"}},
        "resource": {f"terraform-provider-{provider}": {"probe": {
            "provider": provider, "resource_name": "probe", "system": [{"host_name": "family-probe"}],
        }}},
    }))
    with listeners([port], tmp_path, [f"probe:{family}:{release}"]):
        run(["terraform", "plan", "-input=false", "-no-color", "-out=create.plan", "-detailed-exitcode"], tf, env, code=2)
        run(["terraform", "apply", "-input=false", "-no-color", "create.plan"], tf, env)
        run(["terraform", "plan", "-input=false", "-no-color", "-detailed-exitcode"], tf, env)
        run(["terraform", "destroy", "-input=false", "-no-color", "-auto-approve"], tf, env)
    state = json.loads((tmp_path / "state.json").read_text())["probe"]
    assert any("<host-name" in rpc and ">family-probe</host-name>" in rpc for rpc in state["rpc_log"])
    assert not state["running_config"] or ET.fromstring(state["running_config"]).find(".//host-name") is None
