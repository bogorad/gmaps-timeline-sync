{
  lib,
  buildGoModule,
  makeWrapper,
  nodejs,
}:
buildGoModule {
  pname = "gmaps-timeline-sync";
  version = "0.1.0";
  src = lib.cleanSource ../.;
  vendorHash = "sha256-ZG+eQhOHW5J1WLm2WZ57ywXA+NobgMorRJkR2Mkb2fY=";
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
  ];
  nativeBuildInputs = [ makeWrapper ];
  preCheck = ''
    go vet ./...
  '';
  # The browser search for names uses the browser connection of the login.
  postInstall = ''
    install -Dm644 -t $out/libexec gmaps-timeline-places gmaps-timeline-login
    makeWrapper ${lib.getExe nodejs} $out/bin/gmaps-timeline-places --add-flags $out/libexec/gmaps-timeline-places
  '';
  meta = {
    description = "Download and export a user's own encrypted Google Maps Timeline backup";
    license = lib.licenses.mit;
    mainProgram = "gmaps-timeline-sync";
    platforms = lib.platforms.unix;
  };
}
