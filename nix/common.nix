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

  loadCredential = lib.optional (!cfg.credentialsEncrypted) "credentials:${cfg.credentialsFile}";
  loadCredentialEncrypted = lib.optional cfg.credentialsEncrypted "credentials:${cfg.credentialsFile}";
  placesCredential = lib.optional (
    cfg.places == "api" && cfg.placesApiKeyFile != null
  ) "places-api-key:${cfg.placesApiKeyFile}";

  # The search for names is its own unit: it can take hours, and the next daily
  # download must not wait for it.
  placesUnit = "gmaps-timeline-sync-places.service";

  timer = {
    OnCalendar = cfg.onCalendar;
    RandomizedDelaySec = cfg.randomizedDelaySec;
    Persistent = true;
  };
}
