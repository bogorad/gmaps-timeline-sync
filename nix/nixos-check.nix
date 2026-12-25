# Evaluate the NixOS module in a small system.
{ pkgs }:
let
  lib = pkgs.lib;
  evaluate =
    settings:
    (import "${pkgs.path}/nixos/lib/eval-config.nix" {
      system = null;
      modules = [
        ./nixos.nix
        {
          nixpkgs.pkgs = pkgs;
          system.stateVersion = lib.trivial.release;
          services.gmaps-timeline-sync = {
            enable = true;
            credentialsFile = "/etc/gmaps-timeline-sync.json";
          }
          // settings;
        }
      ];
    }).config;
  failed =
    config:
    lib.filter (message: lib.hasInfix "gmaps-timeline-sync" message) (
      map (a: a.message) (lib.filter (a: !a.assertion) config.assertions)
    );

  plain = evaluate { };
  inHome = evaluate {
    placesApiKeyFile = "/etc/places-key";
    outputDir = "/home/example/timeline";
    user = "example";
  };
  wrongUser = evaluate { outputDir = "/home/example/timeline"; };
  service = config: config.systemd.services.gmaps-timeline-sync.serviceConfig;
in
assert failed plain == [ ];
assert failed inHome == [ ];
assert lib.length (failed wrongUser) == 1;
assert (service plain).ProtectHome == true;
assert (service plain).ReadWritePaths == [ ];
assert (service inHome).ProtectHome == "read-only";
assert (service inHome).ReadWritePaths == [ "/home/example/timeline" ];
assert lib.elem "places-api-key:/etc/places-key" (service inHome).LoadCredential;
pkgs.runCommand "gmaps-timeline-sync-nixos-check" { } ''
  printf '%s\n' ${(service plain).ExecStart} ${(service inHome).ExecStart} >$out
''
