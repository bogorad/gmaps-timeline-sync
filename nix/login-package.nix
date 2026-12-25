{
  lib,
  stdenvNoCC,
  makeWrapper,
  nodejs,
}:
stdenvNoCC.mkDerivation {
  pname = "gmaps-timeline-login";
  version = "0.1.0";
  src = lib.cleanSource ../.;
  nativeBuildInputs = [ makeWrapper ];
  installPhase = ''
    runHook preInstall
    install -Dm644 -t $out/libexec gmaps-timeline-login
    makeWrapper ${lib.getExe nodejs} $out/bin/gmaps-timeline-login --add-flags $out/libexec/gmaps-timeline-login
    $out/bin/gmaps-timeline-login --help
    runHook postInstall
  '';
  meta = {
    description = "Browser login for gmaps-timeline-sync";
    license = lib.licenses.mit;
    mainProgram = "gmaps-timeline-login";
    platforms = lib.platforms.unix;
  };
}
