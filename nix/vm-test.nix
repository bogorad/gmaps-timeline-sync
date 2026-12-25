{ pkgs }:
let
  state = "/var/lib/gmaps-timeline-sync";
  credentials = "/etc/gmaps-timeline-sync.json";
  keyFile = "/etc/gmaps-timeline-sync.places-key";
  environment = {
    GMAPS_TIMELINE_OAUTH_URL = "http://127.0.0.1:18080/auth";
    GMAPS_TIMELINE_SYNC_URL = "http://127.0.0.1:18080/sync";
    GMAPS_TIMELINE_PLACES_URL = "http://127.0.0.1:18080/places/";
  };
  # The test starts the services many times in a short time.
  service = {
    inherit environment;
    unitConfig.StartLimitIntervalSec = 0;
  };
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
      # Fails one time, then records each delivery.
      onNewFile = pkgs.writeShellScript "first-failure" ''
        if [ ! -e ${state}/.failed ]; then
          touch ${state}/.failed
          exit 1
        fi
        echo "$1" >>${state}/delivered
      '';
    };
    systemd.services.gmaps-timeline-sync = service;
    systemd.services.gmaps-timeline-sync-places = service;
    environment.systemPackages = [ pkgs.curl ];
  };
  testScript = ''
    import json
    import shlex

    sync = "systemctl start gmaps-timeline-sync.service"
    units = "-u gmaps-timeline-sync.service -u gmaps-timeline-sync-places.service"

    def idle():
        machine.wait_until_fails("systemctl list-jobs --no-legend | grep gmaps-timeline >/dev/null")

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
    machine.succeed(f"umask 077; echo {shlex.quote(json.dumps(account))} > ${credentials}")
    machine.succeed(f"umask 077; echo {api_key} > ${keyFile}; echo {token} > /root/master")
    machine.succeed(
        "MASTER_FILE=/root/master ${pkgs.nodejs}/bin/node ${../tests/fake-google.mjs} >/tmp/fake-google.log 2>&1 &"
    )
    machine.wait_until_succeeds("curl -fsS http://127.0.0.1:18080/health", timeout=30)

    new_files = "test $(find ${state}/out -name 'Timeline-2*.json' | wc -l) -eq "
    delivered = "test $(wc -l < ${state}/delivered) -eq "

    with subtest("onNewFile failure does not save the state"):
        machine.fail(sync)
        machine.succeed("test ! -e ${state}/state.json")
        machine.succeed("test -s ${state}/archive/index.json")
        idle()

    with subtest("the next run delivers, saves the state, and finds the names"):
        machine.succeed(sync)
        machine.succeed("test -s ${state}/state.json")
        # The file of the failed run is gone.
        machine.succeed(new_files + "1")
        machine.succeed(delivered + "1")
        idle()
        machine.succeed("grep -q 'Synthetic Place' ${state}/out/Timeline-full.json")

    with subtest("a second run writes no new file"):
        machine.succeed(sync)
        idle()
        machine.succeed(new_files + "1")
        machine.succeed(delivered + "1")

    with subtest("a failed search for names does not repeat the delivery"):
        machine.succeed("rm ${state}/place_cache_api.json && echo refused-key > ${keyFile}")
        machine.succeed(sync)
        machine.wait_until_succeeds("systemctl is-failed gmaps-timeline-sync-places.service")
        machine.succeed("test -s ${state}/state.json")
        machine.succeed(sync)
        idle()
        machine.succeed(new_files + "1")
        machine.succeed(delivered + "1")
        machine.succeed(f"echo {api_key} > ${keyFile}")

    with subtest("wrong credentials fail"):
        machine.succeed("sed -i 's/\"master_token\": \"/&wrong-/' ${credentials}")
        machine.fail(sync)
        idle()
        machine.succeed("journalctl -u gmaps-timeline-sync.service | grep 'new login is necessary' >/dev/null")

    with subtest("secrets are not in the journal and not in the store"):
        machine.fail(f"journalctl {units} --no-pager | grep -F -e {token} -e {api_key} -e 0123456789abcdef")
        for name in ["gmaps-timeline-sync", "gmaps-timeline-sync-places"]:
            unit = f"/etc/systemd/system/{name}.service"
            runner = machine.succeed(f"grep -oP '^ExecStart=\\K\\S+' {unit}").strip()
            machine.succeed(f"test -x {runner}")
            machine.fail(f"grep -r -F -e {token} -e {api_key} {unit} {runner}")
  '';
}
