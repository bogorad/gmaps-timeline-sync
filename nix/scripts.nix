# The scripts of the two services. writeShellApplication checks them with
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
  fullExport = lib.optionalString cfg.fullExport ''
    ${program} export -state-dir ${state} -format full \
      -o ${lib.escapeShellArg "${outputDir}/Timeline-full.json"} || exit 1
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
  ]
  ++ lib.optionals (cfg.onNewFile != null) [
    "-exec"
    "${cfg.onNewFile}"
  ]
  ++ lib.optionals (cfg.startDate != null) [
    "-start"
    cfg.startDate
  ]
  ++ lib.concatMap (prefix: [
    "-main-device"
    prefix
  ]) cfg.mainDevices;

  search =
    {
      api = ''-method api -api-key-file "$CREDENTIALS_DIRECTORY/places-api-key"'';
      browser = "-method browser -browser ${lib.escapeShellArg (lib.getExe chromium)}";
    }
    .${cfg.places};
in
{
  # Status 3 (old backup) comes after the data was delivered.
  sync = script "gmaps-timeline-sync-run" ''
    ${program} sync -credentials "$CREDENTIALS_DIRECTORY/credentials" ${lib.escapeShellArgs arguments}
    status=$?
    if [ "$status" -ne 0 ] && [ "$status" -ne 3 ]; then exit "$status"; fi
    ${fullExport}
    exit "$status"
  '';

  # A search that stopped has names too, so the full export is made again.
  places = script "gmaps-timeline-sync-places-run" ''
    ${program} places -state-dir ${state} ${search}
    status=$?
    ${fullExport}
    exit "$status"
  '';
}
