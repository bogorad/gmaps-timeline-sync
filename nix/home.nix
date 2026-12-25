{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.gmaps-timeline-sync;
  # Some secret tools give a path with $XDG_RUNTIME_DIR, which systemd writes
  # as %t.
  unitCfg = cfg // {
    credentialsFile =
      lib.replaceStrings [ "\${XDG_RUNTIME_DIR}" "$XDG_RUNTIME_DIR" ] [ "%t" "%t" ]
        cfg.credentialsFile;
  };
  common = import ./common.nix {
    inherit lib;
    cfg = unitCfg;
  };
  stateDir = "${config.xdg.stateHome}/gmaps-timeline-sync";
  outputDir = if cfg.outputDir == null then "${stateDir}/out" else cfg.outputDir;
  scripts = pkgs.callPackage ./scripts.nix { inherit cfg stateDir outputDir; };
  secretServices = [
    "agenix.service"
    "sops-nix.service"
  ];
  serviceConfig = {
    Type = "oneshot";
    StateDirectory = "gmaps-timeline-sync";
    StateDirectoryMode = "0700";
    UMask = "0077";
  };
in
{
  options.services.gmaps-timeline-sync = import ./options.nix {
    inherit lib;
    defaultPackage = pkgs.callPackage ./package.nix { };
  };

  config = lib.mkIf cfg.enable {
    inherit (common) assertions;

    systemd.user.services.gmaps-timeline-sync = {
      Unit = {
        Description = "Download Google Maps Timeline backup";
        After = secretServices;
        Wants = lib.optional (cfg.places != null) common.placesUnit;
      };
      Service = serviceConfig // {
        LoadCredential = common.loadCredential;
        LoadCredentialEncrypted = common.loadCredentialEncrypted;
        ExecStart = scripts.sync;
      };
    };
    systemd.user.services.gmaps-timeline-sync-places = lib.mkIf (cfg.places != null) {
      Unit = {
        Description = "Find the names of new places of the Google Maps Timeline";
        After = secretServices ++ [ "gmaps-timeline-sync.service" ];
      };
      Service = serviceConfig // {
        LoadCredential = common.placesCredential;
        ExecStart = scripts.places;
      };
    };
    systemd.user.timers.gmaps-timeline-sync = {
      Unit.Description = "Daily Google Maps Timeline backup";
      Timer = common.timer;
      Install.WantedBy = [ "timers.target" ];
    };
  };
}
