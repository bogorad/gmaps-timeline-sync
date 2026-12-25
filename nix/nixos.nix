{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.gmaps-timeline-sync;
  common = import ./common.nix { inherit lib cfg; };
  defaultName = "gmaps-timeline-sync";
  stateDir = "/var/lib/gmaps-timeline-sync";
  outputDir = if cfg.outputDir == null then "${stateDir}/out" else cfg.outputDir;
  inHome = lib.any (prefix: lib.hasPrefix prefix outputDir) [
    "/home/"
    "/root/"
    "/run/user/"
  ];
  browser = cfg.places == "browser";
  scripts = pkgs.callPackage ./scripts.nix { inherit cfg stateDir outputDir; };

  serviceConfig = {
    Type = "oneshot";
    User = cfg.user;
    Group = cfg.group;
    StateDirectory = "gmaps-timeline-sync";
    StateDirectoryMode = "0700";
    UMask = "0077";
    NoNewPrivileges = true;
    PrivateTmp = true;
    PrivateDevices = true;
    ProtectSystem = "strict";
    # An output directory in a home stays visible and writable.
    ProtectHome = if inHome then "read-only" else true;
    # The state directory is writable without a line here.
    ReadWritePaths = lib.optional (cfg.outputDir != null) cfg.outputDir;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectControlGroups = true;
    RestrictAddressFamilies = [
      "AF_UNIX"
      "AF_INET"
      "AF_INET6"
    ];
    RestrictNamespaces = true;
    LockPersonality = true;
    CapabilityBoundingSet = "";
    AmbientCapabilities = "";
  };
in
{
  options.services.gmaps-timeline-sync =
    import ./options.nix {
      inherit lib;
      defaultPackage = pkgs.callPackage ./package.nix { };
    }
    // {
      user = lib.mkOption {
        type = lib.types.str;
        default = defaultName;
        description = "User of the services and of onNewFile. Another name must be an existing user.";
      };
      group = lib.mkOption {
        type = lib.types.str;
        default = defaultName;
        description = "Group of the services. Another name must be an existing group.";
      };
    };

  config = lib.mkIf cfg.enable {
    assertions = common.assertions ++ [
      {
        assertion = !inHome || cfg.user != defaultName;
        message = "services.gmaps-timeline-sync.outputDir is in a home directory: set services.gmaps-timeline-sync.user to the owner of that directory, or choose a directory outside of the homes";
      }
    ];

    # Only the own user and group are created here. An existing user, for
    # example of another service, keeps its definition.
    users.groups = lib.mkIf (cfg.group == defaultName) { ${defaultName} = { }; };
    users.users = lib.mkIf (cfg.user == defaultName) {
      ${defaultName} = {
        isSystemUser = true;
        group = cfg.group;
        home = stateDir;
      };
    };

    systemd.tmpfiles.rules = lib.optional (
      cfg.outputDir != null
    ) "d \"${cfg.outputDir}\" 0750 ${cfg.user} ${cfg.group} -";

    systemd.services.gmaps-timeline-sync = {
      description = "Download Google Maps Timeline backup";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ] ++ lib.optional (cfg.places != null) common.placesUnit;
      serviceConfig = serviceConfig // {
        LoadCredential = common.loadCredential;
        LoadCredentialEncrypted = common.loadCredentialEncrypted;
        ExecStart = scripts.sync;
      };
    };

    systemd.services.gmaps-timeline-sync-places = lib.mkIf (cfg.places != null) {
      description = "Find the names of new places of the Google Maps Timeline";
      after = [
        "network-online.target"
        "gmaps-timeline-sync.service"
      ];
      wants = [ "network-online.target" ];
      environment = lib.optionalAttrs browser { HOME = stateDir; };
      serviceConfig =
        serviceConfig
        // {
          LoadCredential = common.placesCredential;
          ExecStart = scripts.places;
        }
        // lib.optionalAttrs browser {
          # The sandbox of Chromium needs namespaces.
          RestrictNamespaces = false;
          RestrictAddressFamilies = serviceConfig.RestrictAddressFamilies ++ [ "AF_NETLINK" ];
        };
    };

    systemd.timers.gmaps-timeline-sync = {
      description = "Daily Google Maps Timeline backup";
      wantedBy = [ "timers.target" ];
      timerConfig = common.timer;
    };
  };
}
