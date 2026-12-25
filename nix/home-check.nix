# Evaluate the Home Manager module with small stubs for the options of Home
# Manager that it uses, and build its scripts.
{ pkgs }:
let
  lib = pkgs.lib;
  stubs = {
    options.home.homeDirectory = lib.mkOption {
      type = lib.types.str;
      default = "/home/example";
    };
    options.xdg.stateHome = lib.mkOption {
      type = lib.types.str;
      default = "/home/example/.local/state";
    };
    options.assertions = lib.mkOption {
      type = lib.types.listOf lib.types.unspecified;
      default = [ ];
    };
    options.systemd.user.services = lib.mkOption {
      type = lib.types.attrsOf lib.types.anything;
      default = { };
    };
    options.systemd.user.timers = lib.mkOption {
      type = lib.types.attrsOf lib.types.anything;
      default = { };
    };
  };
  evaluate =
    settings:
    (lib.evalModules {
      specialArgs = { inherit pkgs; };
      modules = [
        ./home.nix
        stubs
        {
          services.gmaps-timeline-sync = {
            enable = true;
          }
          // settings;
        }
      ];
    }).config;
  failed = config: map (a: a.message) (lib.filter (a: !a.assertion) config.assertions);

  plain = evaluate { credentialsFile = "/home/example/credentials.json"; };
  all = evaluate {
    credentialsFile = "\${XDG_RUNTIME_DIR}/agenix/timeline";
    credentialsEncrypted = true;
    places = "api";
    placesApiKeyFile = "/home/example/key";
    onNewFile = pkgs.writeShellScript "on-new-file" "true";
    startDate = "2025-01-01T00:00:00Z";
    mainDevices = [ "Main Phone" ];
  };
  browser = evaluate {
    credentialsFile = "/home/example/credentials.json";
    places = "browser";
    fullExport = false;
  };
  inStore = evaluate {
    credentialsFile = "${builtins.storeDir}/x";
    places = "api";
  };
  services = config: config.systemd.user.services;
  service = config: (services config).gmaps-timeline-sync.Service;
  places = config: (services config).gmaps-timeline-sync-places.Service;
in
assert failed plain == [ ];
assert failed all == [ ];
assert failed browser == [ ];
assert lib.length (failed inStore) == 2;
assert (service plain).LoadCredential == [ "credentials:/home/example/credentials.json" ];
assert (service all).LoadCredential == [ ];
assert (places all).LoadCredential == [ "places-api-key:/home/example/key" ];
assert !((services plain) ? gmaps-timeline-sync-places);
assert (services all).gmaps-timeline-sync.Unit.Wants == [ "gmaps-timeline-sync-places.service" ];
assert (service all).LoadCredentialEncrypted == [ "credentials:%t/agenix/timeline" ];
assert plain.systemd.user.timers.gmaps-timeline-sync.Timer.OnCalendar == "*-*-* 05:30:00";
pkgs.runCommand "gmaps-timeline-sync-home-check" { } ''
  printf '%s\n' ${(service plain).ExecStart} ${(service all).ExecStart} ${(service browser).ExecStart} \
      ${(places all).ExecStart} ${(places browser).ExecStart} >$out
''
