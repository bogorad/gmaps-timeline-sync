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
  names = evaluate {
    places = "browser";
    outputDir = "/home/example/timeline";
    user = "example";
  };
  wrongUser = evaluate { outputDir = "/home/example/timeline"; };
  service = config: config.systemd.services.gmaps-timeline-sync.serviceConfig;
  search = config: config.systemd.services.gmaps-timeline-sync-places.serviceConfig;
in
assert failed plain == [ ];
assert failed names == [ ];
assert lib.length (failed wrongUser) == 1;
assert (service plain).ProtectHome == true;
assert (service plain).ReadWritePaths == [ ];
assert !(plain.systemd.services ? gmaps-timeline-sync-places);
assert (service names).ProtectHome == "read-only";
assert (service names).ReadWritePaths == [ "/home/example/timeline" ];
assert (service names).RestrictNamespaces;
assert !(search names).RestrictNamespaces;
assert lib.elem "gmaps-timeline-sync-places.service"
  names.systemd.services.gmaps-timeline-sync.wants;
assert lib.elem "gmaps-timeline-sync.service"
  names.systemd.services.gmaps-timeline-sync-places.after;
pkgs.runCommand "gmaps-timeline-sync-nixos-check" { } ''
  printf '%s\n' ${(service plain).ExecStart} ${(search names).ExecStart} >$out
''
