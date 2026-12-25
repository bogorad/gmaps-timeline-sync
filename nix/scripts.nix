# The two scripts of the service. writeShellApplication checks them with
# ShellCheck when they are built.
{
  lib,
  writeShellApplication,
  cfg,
  stateDir,
  outputDir,
  chromium,
}:
let
  program = "${cfg.package}/bin/gmaps-timeline-sync";
  script =
    name: text:
    lib.getExe (writeShellApplication {
      inherit name text;
      bashOptions = [ ];
    });
  state = lib.escapeShellArg stateDir;
  places =
    {
      api = ''-method api -api-key-file "$CREDENTIALS_DIRECTORY/places-api-key"'';
      browser = "-method browser -browser ${lib.escapeShellArg (lib.getExe chromium)}";
    }
    .${cfg.places};

  # The data goes out first: the search for names can take hours. A failed
  # search does not stop the delivery.
  hook = script "gmaps-timeline-sync-hook" ''
    ${lib.optionalString (cfg.onNewFile != null) ''
      ${lib.escapeShellArg "${cfg.onNewFile}"} "$1" || exit 1
    ''}
    ${lib.optionalString (cfg.places != null) ''
      ${program} places -state-dir ${state} ${places} \
        || echo "the names of places are not complete; the next run continues" >&2
    ''}
    ${lib.optionalString cfg.fullExport ''
      ${program} export -state-dir ${state} -format full \
        -o ${lib.escapeShellArg "${outputDir}/Timeline-full.json"} || exit 1
    ''}
    exit 0
  '';

  arguments = [
    "-state-dir"
    stateDir
    "-out-dir"
    outputDir
    "-settle"
    cfg.settle
    "-stale-after"
    cfg.staleAfter
    "-exec"
    hook
  ]
  ++ lib.optionals (cfg.startDate != null) [
    "-start"
    cfg.startDate
  ]
  ++ lib.concatMap (prefix: [
    "-main-device"
    prefix
  ]) cfg.mainDevices;
in
script "gmaps-timeline-sync-run" ''
  exec ${program} sync -credentials "$CREDENTIALS_DIRECTORY/credentials" ${lib.escapeShellArgs arguments}
''
