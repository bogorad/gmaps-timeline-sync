{ lib, defaultPackage }:
{
  enable = lib.mkEnableOption "gmaps-timeline-sync";

  package = lib.mkOption {
    type = lib.types.package;
    default = defaultPackage;
    description = "The gmaps-timeline-sync package.";
  };

  credentialsFile = lib.mkOption {
    type = lib.types.str;
    default = "";
    description = "Path to the credentials file outside the Nix store.";
  };

  credentialsEncrypted = lib.mkOption {
    type = lib.types.bool;
    default = false;
    description = "Load the credentials with systemd LoadCredentialEncrypted.";
  };

  outputDir = lib.mkOption {
    type = lib.types.nullOr lib.types.str;
    default = null;
    description = "Directory for new-data files. Null uses the state directory.";
  };

  startDate = lib.mkOption {
    type = lib.types.nullOr lib.types.str;
    default = null;
    description = "First run: only data after this RFC3339 time.";
  };

  mainDevices = lib.mkOption {
    type = lib.types.listOf lib.types.str;
    default = [ ];
    description = "Model prefixes of devices with priority.";
  };

  staleAfter = lib.mkOption {
    type = lib.types.str;
    default = "168h";
    description = "Report a failure when the newest backup is older.";
  };

  onCalendar = lib.mkOption {
    type = lib.types.str;
    default = "*-*-* 05:30:00";
    description = "Daily run time.";
  };

  randomizedDelaySec = lib.mkOption {
    type = lib.types.str;
    default = "20min";
    description = "Random delay before each run.";
  };

  onNewFile = lib.mkOption {
    type = lib.types.nullOr lib.types.path;
    default = null;
    description = "Program run as PROGRAM FILE after each new data file. The data counts as delivered when it ends with status 0.";
  };

  fullExport = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = "Make Timeline-full.json again after each run.";
  };

  placesApiKeyFile = lib.mkOption {
    type = lib.types.nullOr lib.types.str;
    default = null;
    description = "Path to a Places API key, outside the Nix store. With a key, the names of new places are found after each run.";
  };
}
