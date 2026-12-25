{ lib, buildGoModule }:
buildGoModule {
  pname = "gmaps-timeline-sync";
  version = "0.1.0";
  src = lib.cleanSource ../.;
  vendorHash = null; # the Go standard library only
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
  ];
  preCheck = ''
    go vet ./...
  '';
  meta = {
    description = "Download and export a user's own encrypted Google Maps Timeline backup";
    license = lib.licenses.mit;
    mainProgram = "gmaps-timeline-sync";
    platforms = lib.platforms.unix;
  };
}
