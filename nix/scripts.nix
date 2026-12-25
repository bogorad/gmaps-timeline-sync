# The script of the service. writeShellApplication checks it with ShellCheck
# when it is built.
{
  lib,
  writeShellApplication,
  cfg,
  stateDir,
  outputDir,
}:
let
  program = "${cfg.package}/bin/gmaps-timeline-sync";
  state = lib.escapeShellArg stateDir;

  arguments = [
    "-state-dir"
    stateDir
    "-out-dir"
    outputDir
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
in
# The names and the full export come after sync has saved its state: their
# failure shows, and never gives the same data to onNewFile again. Status 3
# (old backup) comes after the data was delivered.
lib.getExe (writeShellApplication {
  name = "gmaps-timeline-sync-run";
  bashOptions = [ ];
  text = ''
    ${program} sync -credentials "$CREDENTIALS_DIRECTORY/credentials" ${lib.escapeShellArgs arguments}
    status=$?
    if [ "$status" -ne 0 ] && [ "$status" -ne 3 ]; then exit "$status"; fi
    ${lib.optionalString (cfg.placesApiKeyFile != null) ''
      ${program} places -state-dir ${state} -api-key-file "$CREDENTIALS_DIRECTORY/places-api-key" || status=1
    ''}
    ${lib.optionalString cfg.fullExport ''
      ${program} export -state-dir ${state} -o ${lib.escapeShellArg "${outputDir}/Timeline-full.json"} || status=1
    ''}
    exit "$status"
  '';
})
