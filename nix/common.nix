# What the NixOS and the Home Manager module share.
{ lib, cfg }:
{
  assertions = [
    {
      assertion = cfg.credentialsFile != "";
      message = "services.gmaps-timeline-sync.credentialsFile is required";
    }
    {
      assertion = !(lib.hasPrefix builtins.storeDir cfg.credentialsFile);
      message = "services.gmaps-timeline-sync.credentialsFile must be outside the Nix store";
    }
    {
      assertion = cfg.places != "api" || cfg.placesApiKeyFile != null;
      message = "services.gmaps-timeline-sync.placesApiKeyFile is required for places = \"api\"";
    }
    {
      assertion = cfg.placesApiKeyFile == null || !(lib.hasPrefix builtins.storeDir cfg.placesApiKeyFile);
      message = "services.gmaps-timeline-sync.placesApiKeyFile must be outside the Nix store";
    }
  ];

  loadCredential =
    lib.optional (!cfg.credentialsEncrypted) "credentials:${cfg.credentialsFile}"
    ++ lib.optional (cfg.placesApiKeyFile != null) "places-api-key:${cfg.placesApiKeyFile}";
  loadCredentialEncrypted = lib.optional cfg.credentialsEncrypted "credentials:${cfg.credentialsFile}";

  timer = {
    OnCalendar = cfg.onCalendar;
    RandomizedDelaySec = cfg.randomizedDelaySec;
    Persistent = true;
  };
}
