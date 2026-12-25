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
  runner = pkgs.callPackage ./scripts.nix { inherit cfg stateDir outputDir; };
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
        description = "User of the service and of onNewFile. Another name must be an existing user.";
      };
      group = lib.mkOption {
        type = lib.types.str;
        default = defaultName;
        description = "Group of the service. Another name must be an existing group.";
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
      wants = [ "network-online.target" ];
      serviceConfig = {
        Type = "oneshot";
        User = cfg.user;
        Group = cfg.group;
        StateDirectory = "gmaps-timeline-sync";
        StateDirectoryMode = "0700";
        UMask = "0077";
        LoadCredential = common.loadCredential;
        LoadCredentialEncrypted = common.loadCredentialEncrypted;
        ExecStart = runner;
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
    };

    systemd.timers.gmaps-timeline-sync = {
      description = "Daily Google Maps Timeline backup";
      wantedBy = [ "timers.target" ];
      timerConfig = common.timer;
    };
  };
}
