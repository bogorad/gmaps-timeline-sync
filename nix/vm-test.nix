{ pkgs }:
let
  state = "/var/lib/gmaps-timeline-sync";
  credentials = "/etc/gmaps-timeline-sync.json";
  keyFile = "/etc/gmaps-timeline-sync.places-key";
in
pkgs.testers.runNixOSTest {
  name = "gmaps-timeline-sync";
  nodes.machine = {
    imports = [ ./nixos.nix ];
    services.gmaps-timeline-sync = {
      enable = true;
      credentialsFile = credentials;
      places = "api";
      placesApiKeyFile = keyFile;
      # Fails one time.
      onNewFile = pkgs.writeShellScript "first-failure" ''
        if [ ! -e ${state}/.failed ]; then
          touch ${state}/.failed
          exit 1
        fi
      '';
    };
    systemd.services.gmaps-timeline-sync.environment = {
      GMAPS_TIMELINE_OAUTH_URL = "http://127.0.0.1:18080/auth";
      GMAPS_TIMELINE_SYNC_URL = "http://127.0.0.1:18080/sync";
      GMAPS_TIMELINE_PLACES_URL = "http://127.0.0.1:18080/places/";
    };
    environment.systemPackages = [ pkgs.curl ];
  };
  testScript = ''
    import shlex

    machine.wait_for_unit("multi-user.target")

    # The secrets are made at run time, so they cannot be in the Nix store.
    token = machine.succeed("head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'").strip()
    api_key = "key-" + token[::-1]
    account = {
        "email": "synthetic@example.com",
        "android_id": "0123456789abcdef",
        "master_token": token,
        "key": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=",
    }
    import json
    machine.succeed(f"umask 077; echo {shlex.quote(json.dumps(account))} > ${credentials}")
    machine.succeed(f"umask 077; echo {api_key} > ${keyFile}; echo {token} > /root/master")
    machine.succeed(
        "MASTER_FILE=/root/master ${pkgs.nodejs}/bin/node ${../tests/fake-google.mjs} >/tmp/fake-google.log 2>&1 &"
    )
    machine.wait_until_succeeds("curl -fsS http://127.0.0.1:18080/health", timeout=30)

    new_files = "test $(find ${state}/out -name 'Timeline-2*.json' | wc -l) -eq "

    with subtest("onNewFile failure does not save the state"):
        machine.fail("systemctl start gmaps-timeline-sync.service")
        machine.succeed("test ! -e ${state}/state.json")
        machine.succeed("test -s ${state}/archive/index.json")

    machine.succeed("rm -r ${state}/out")

    with subtest("the next run writes a file, the state, names, and the full export"):
        machine.succeed("systemctl start gmaps-timeline-sync.service")
        machine.succeed("test -s ${state}/state.json")
        machine.succeed(new_files + "1")
        machine.succeed("grep -q 'Synthetic Place' ${state}/out/Timeline-full.json")

    with subtest("a second run writes no new file"):
        machine.succeed("systemctl start gmaps-timeline-sync.service")
        machine.succeed(new_files + "1")

    with subtest("wrong credentials fail"):
        machine.succeed("sed -i 's/\"master_token\": \"/&wrong-/' ${credentials}")
        machine.fail("systemctl start gmaps-timeline-sync.service")
        machine.succeed("journalctl -u gmaps-timeline-sync.service | grep 'new login is necessary' >/dev/null")

    with subtest("secrets are not in the journal and not in the store"):
        machine.fail(f"journalctl -u gmaps-timeline-sync.service --no-pager | grep -F -e {token} -e {api_key} -e 0123456789abcdef")
        unit = "/etc/systemd/system/gmaps-timeline-sync.service"
        runner = machine.succeed(f"grep -oP '^ExecStart=\\K\\S+' {unit}").strip()
        machine.succeed(f"test -x {runner}")
        machine.fail(f"grep -r -F -e {token} -e {api_key} {unit} {runner}")
  '';
}
