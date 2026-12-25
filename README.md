# gmaps-timeline-sync

[![License: MIT](https://img.shields.io/badge/License-MIT-0891b2.svg)](LICENSE)

Get your own Google Maps Timeline as JSON, each day, without your phone in your hand.

Since 2024 the Timeline is on the phone and no longer on the Google website. The phone can keep an encrypted backup at Google. `gmaps-timeline-sync` downloads this backup, decrypts it on your machine, and keeps **all** of it.

- **Archive:** everything that Google sends, without a filter. The archive only grows. It keeps an entry also when Google or the phone deletes it later.
- **Full export:** one JSON file with all visits, movements, paths and trips, with names of places, travel modes, descriptions and GPS tracks. Also as SQLite.
- **New data each day:** a small JSON file in the format of the phone export (`semanticSegments`) for other programs, for example [Dawarich](https://github.com/Freika/dawarich).
- **Report:** how far, how long and how often you moved with each travel mode.

- Go for the data, JavaScript for the login and for the names of places through a browser. No Python.
- Packages and modules for **NixOS** and **Home Manager**, with a systemd service and a daily timer.
- Your data goes only from Google to your machine. Only the search for names of places sends something: the place numbers of Google, back to Google.

> [!IMPORTANT]
> This project has no connection with Google. The protocol is not documented and can change at any time. Use it only for your own account.

## Contents

1. [Before you start](#before-you-start)
2. [Log in](#log-in)
3. [Store the credentials](#store-the-credentials)
4. [NixOS](#nixos)
5. [Home Manager](#home-manager)
6. [Without Nix modules](#without-nix-modules)
7. [Options](#options)
8. [What it saves](#what-it-saves)
9. [Names of places](#names-of-places)
10. [Travel modes](#travel-modes)
11. [How it finds new data](#how-it-finds-new-data)
12. [Messages](#messages)
13. [Example: Dawarich](#example-dawarich)
14. [How it works](#how-it-works)
15. [Work of others](#work-of-others)

## Before you start

**The backup must be on, on the phone:** Google Maps → your picture → **Timeline** → cloud symbol → **Backup**. Without it, there is no data at Google. The phone sends the backup in the background, mostly on Wi-Fi.

You also need Chromium or Chrome for the login, one time.

## Log in

```bash
nix run github:bogorad/gmaps-timeline-sync#gmaps-timeline-login -- \
  --start-browser chromium --out credentials.json
```

1. A browser window with a new, empty profile opens. Sign in to Google. If Google shows terms, accept them.
2. A second page opens and asks for your password again. This page gives the key of your Timeline.
3. The program writes `credentials.json` with mode `0600` and closes the browser.

You type the password only into the page of Google. The program never asks for it.

Use `--port 9222` with a Chromium that already has remote debugging enabled. Use `--oauth-token-file FILE` when the sign-in was done in another browser: `FILE` holds the value of the `oauth_token` cookie. The key page still needs a browser. Use `--folsom-file FolsomKeyStore.pb` when you already have the key store of an Android device. With both, no browser is necessary.

Google tells the program the address of the account. `--email ADDRESS` is only necessary when it does not.

The machine with the browser can be a different one from the machine that runs the daily service. Move only the encrypted file between them.

## Store the credentials

> [!CAUTION]
> **Treat this file as your Google password.** It holds a *master token*. This token can open much more of your Google account than the Timeline. Do not put it into Git or into the Nix store without encryption.

The file holds four values: `email`, `android_id`, `master_token`, and `key`. The program reads it and never writes it.

| Method | Good for |
| --- | --- |
| [sops-nix](#sops-nix) | You already keep secrets in your configuration repository |
| [agenix](#agenix) | The same, with `age` files |
| [systemd-creds](#systemd-creds) | One machine, no other tool |
| [Plain file](#plain-file) | A quick test, or a machine with an encrypted disk |

After you store it, delete the plain `credentials.json`.

### sops-nix

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | sops encrypt --filename-override secrets/timeline.json \
      --input-type json --output-type json /dev/stdin > secrets/timeline.json
```

The plain values go only through the pipe. They are never on the disk.

NixOS:

```nix
{ config, ... }:
{
  sops.secrets.timeline = {
    sopsFile = ./secrets/timeline.json;
    format = "json";
    key = ""; # the whole file, not one value of it
  };
  services.gmaps-timeline-sync.credentialsFile = config.sops.secrets.timeline.path;
}
```

Home Manager, with the Home Manager module of sops-nix:

```nix
{ config, ... }:
{
  sops.secrets.timeline = {
    sopsFile = ./secrets/timeline.json;
    format = "json";
    key = ""; # the whole file, not one value of it
  };
  services.gmaps-timeline-sync.credentialsFile = config.sops.secrets.timeline.path;
}
```

### agenix

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | age --encrypt --recipient 'age1...' --output secrets/timeline.age
```

NixOS:

```nix
{ config, ... }:
{
  age.secrets.timeline.file = ./secrets/timeline.age;
  services.gmaps-timeline-sync.credentialsFile = config.age.secrets.timeline.path;
}
```

Home Manager, with the Home Manager module of agenix:

```nix
{ config, ... }:
{
  age.secrets.timeline.file = ./secrets/timeline.age;
  services.gmaps-timeline-sync.credentialsFile = config.age.secrets.timeline.path;
}
```

### systemd-creds

The file can be read only on the machine that made it.

NixOS:

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | sudo systemd-creds encrypt --name=credentials - /etc/gmaps-timeline-sync.cred
```

```nix
{
  services.gmaps-timeline-sync = {
    credentialsFile = "/etc/gmaps-timeline-sync.cred";
    credentialsEncrypted = true;
  };
}
```

Home Manager:

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | systemd-creds encrypt --user --uid=self --name=credentials - ~/.config/gmaps-timeline-sync.cred
```

```nix
{
  services.gmaps-timeline-sync = {
    credentialsFile = "${config.home.homeDirectory}/.config/gmaps-timeline-sync.cred";
    credentialsEncrypted = true;
  };
}
```

### Plain file

```bash
sudo install -m 0600 -o root credentials.json /etc/gmaps-timeline-sync.json   # NixOS
install -m 0600 credentials.json ~/.config/gmaps-timeline-sync.json           # Home Manager
```

NixOS:

```nix
{
  services.gmaps-timeline-sync.credentialsFile = "/etc/gmaps-timeline-sync.json";
}
```

Home Manager:

```nix
{ config, ... }:
{
  services.gmaps-timeline-sync.credentialsFile = "${config.home.homeDirectory}/.config/gmaps-timeline-sync.json";
}
```

Use an absolute string path. A path without quotes can copy the file into the Nix store. The module refuses a path in the store.

### How long they work

| Item | Life | Renewal |
| --- | --- | --- |
| Access token | 1 to 2 hours | Automatic, in each run. It is not stored. |
| Master token | Google gives no end date | Not necessary |
| Timeline key | Until Google changes it | A new login |

You need a new login after a change of the Google password, after you remove the device or session, or after Google creates a new Timeline key epoch. The program tells you.

**To end the access:** change your Google password, or remove the device or session at <https://myaccount.google.com/device-activity>. To delete the file is not sufficient if a copy exists.

## NixOS

```nix
{
  inputs.gmaps-timeline-sync.url = "github:bogorad/gmaps-timeline-sync";

  outputs = { nixpkgs, gmaps-timeline-sync, ... }: {
    nixosConfigurations.example = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        gmaps-timeline-sync.nixosModules.default
        {
          services.gmaps-timeline-sync = {
            enable = true;
            credentialsFile = "/run/secrets/timeline";
          };
        }
      ];
    };
  };
}
```

The service runs each day at 05:30 with its own system user. The files are in `/var/lib/gmaps-timeline-sync/out`.

```bash
sudo systemctl start gmaps-timeline-sync        # run it now
systemctl list-timers gmaps-timeline-sync       # the next run
journalctl -u gmaps-timeline-sync               # what it did
```

## Home Manager

```nix
{ config, ... }:
{
  imports = [ inputs.gmaps-timeline-sync.homeModules.default ];

  services.gmaps-timeline-sync = {
    enable = true;
    credentialsFile = "${config.home.homeDirectory}/.config/gmaps-timeline-sync.json";
  };
}
```

The files are in `~/.local/state/gmaps-timeline-sync/out`.

```bash
systemctl --user start gmaps-timeline-sync
journalctl --user -u gmaps-timeline-sync
```

A user service runs only while you are logged in. For a server, permit it to run always: `loginctl enable-linger "$USER"`.

## Without Nix modules

With Nix, run the program with `nix run github:bogorad/gmaps-timeline-sync -- COMMAND`. Without Nix, build it with Go in a copy of this repository:

```bash
CGO_ENABLED=0 go build -o gmaps-timeline-sync .
```

For `places -method browser`, keep the files `gmaps-timeline-places` and `gmaps-timeline-login` beside the program, and install Node 24 and Chromium.

```bash
gmaps-timeline-sync sync -credentials credentials.json -state-dir data
gmaps-timeline-sync status -state-dir data
gmaps-timeline-sync places -state-dir data -method api -api-key-file key.txt
gmaps-timeline-sync export -state-dir data -format full -o Timeline-full.json
gmaps-timeline-sync report -state-dir data
```

| Command | What it does | Needs Google |
| --- | --- | --- |
| `sync` | Download, archive, and write the new data | Yes |
| `status` | Show each device in the archive: model, number of entries, first and newest date | No |
| `places` | Find names, addresses and categories of new places | Yes |
| `export` | Make a full file from the archive | No |
| `report` | Show the travel modes | No |

The new data goes to `data/out`, or to the folder of `-out-dir`. All commands except `sync` need an archive, so run `sync` first.

## Options

| Module option | Program option | Default | Meaning |
| --- | --- | --- | --- |
| `enable` | | `false` | Service and timer |
| `package` | | this flake | The program |
| `credentialsFile` | `-credentials` | *(necessary)* | Path of the credentials, outside the Nix store |
| `credentialsEncrypted` | | `false` | The file comes from `systemd-creds encrypt` |
| | `-state-dir` | the state directory | Archive, state, and cache of places |
| `outputDir` | `-out-dir` | in the state directory | Folder for the files with new data |
| `fullExport` | | `true` | Make `Timeline-full.json` in `outputDir` again after each run with new data |
| `places` | `-method` | `null` | Names of places: `"api"`, `"browser"`, or `null` for off |
| `placesApiKeyFile` | `-api-key-file` | `null` | Key for the Places API, outside the Nix store |
| `startDate` | `-start` | `null` | First run: only data after this time. `null`: all data |
| `mainDevices` | `-main-device` | `[ ]` | Start of the model names that have priority, see below |
| `settle` | `-settle` | `"48h"` | Wait time for corrections of the phone |
| `staleAfter` | `-stale-after` | `"168h"` | Report a failure when the newest data is older |
| `onNewFile` | `-exec` | `null` | Program to start for each new file. The path of the file is its argument |
| `onCalendar` | | `"*-*-* 05:30:00"` | Time of the daily run |
| `randomizedDelaySec` | | `"20min"` | Random delay |
| `user`, `group` | | own user | NixOS only. `onNewFile` runs as this user |
| | `-format segments\|full\|sqlite` | `segments` | Export format |
| | `-include-deleted` | off | Include entries marked deleted in an export |
| | `-o FILE` | stdout | Write an export to a file |
| | `-limit N` | `0` (all) | Maximum new place lookups |
| | `-delay DURATION` | `50ms` api, `2.5s` browser | Delay between place lookups |
| | `-monthly-limit N` | `4900` | Method `api`: maximum requests in one calendar month |
| | `-browser PATH` | Chromium or Chrome on `PATH` | Method `browser`: the browser to start |
| | `-api-key-file FILE` | necessary for `api` | Read the Places API key from this file |
| | `-import-cache FILE` | none | Copy an arkenoi-format cache before resolving |
| | login `--port PORT` | `9222`; a free port with `--start-browser` | Local Chromium CDP port |
| | login `--email ADDRESS` | from Google | Address of the account |
| | login `--android-id HEX` | random | Device number of 16 hexadecimal digits |
| | login `--timeout MS` | `600000` | Wait time for each step in the browser |
| | login `--start-browser PATH` | none | Start Chromium with a temporary profile |
| | login `--out FILE` | one of `--out` or `--stdout` | Write credentials with mode `0600` |
| | login `--stdout` | none | Write credentials to a non-terminal stream |
| | login `--force` | off | Replace an existing credentials file |
| | login `--oauth-token-file FILE` | browser sign-in | Read a token from another browser |
| | login `--folsom-file FILE` | browser key page | Read a key from `FolsomKeyStore.pb` |

## What it saves

The archive is the safe place for your data. **No rule and no option leaves something out of it:** all devices, trips, deleted entries, and fields that nobody knows yet. It holds each message of Google as it was sent. A message that the program cannot decrypt is kept encrypted. The daily files and the exports are made from it, and you can make them again at any time without Google.

| Export | Command | Content |
| --- | --- | --- |
| Phone format | `export -format segments` | All visits, activities, paths and trips, with `placeId`, `featureId`, place type, probability, and confirmed visits |
| Full | `export -format full` | The same, plus names of places, `trips[]` and `movements[]` |
| SQLite | `export -format sqlite` | Table `semantic_segment_table`, as on an Android phone (`odlh-storage.db`), with all columns that Google sends |

- `trips[]`: dates, destination, a description in one line, stops, kilometres for each travel mode, most important places, and the full GPS track.
- `movements[]`: travel mode, speed, distance, duration, from place, to place, a description, and the GPS track.
- Deleted entries are in the archive. An export has them only with `-include-deleted`.
- `-main-device` has no effect on the archive and on the exports, only on the files with new data.

Make a backup of the state directory. Google can delete old data, for example with the automatic deletion of the Timeline.

## Names of places

The backup has no names, only the exact place number of Google for each visit. `places` finds the name, the address and the category for this number. It never guesses from coordinates.

- **`api`:** the Places API (New) of Google. Fast and official. It needs an API key, and Google can charge money for many places.
- **`browser`:** opens the public page of each place in Chromium, slowly, one after the other. It needs no key. Thousands of places take many hours. An interrupted search continues later. It is your task to obey the terms of Google.

The program never asks Google two times for the same place:

- A name, and also a final "no" (unknown or invalid number, or a page without a name), stays in the cache for all time.
- A temporary failure (network, server error, CAPTCHA, quota, wrong key) is not saved. A later run tries the place again.
- The cache is saved after each answer. One cache serves all devices and all runs, and both methods read it.
- The cache has the format of `timeline-export`. `-import-cache FILE` copies the answers of an existing one.

The method `api` counts its requests in each calendar month (Pacific time, as Google does) and stops before `-monthly-limit`, with exit status 0. The next month continues.

If a place is closed, the full export says so in `placeBusinessStatus`. If the browser shows a different place for a number (merged or moved), the full export has `placeIdMatch: false`.

## Travel modes

```bash
gmaps-timeline-sync report -state-dir data           # kilometres, time and number for each mode
gmaps-timeline-sync report -state-dir data -trips    # also for each trip
gmaps-timeline-sync report -state-dir data -json     # for programs
```

It also shows the longest journeys and movements with a speed that does not agree with their mode.

## How it finds new data

- **Each run downloads the full backup.** Blocks that are already in the archive are not saved again. A small state file holds device numbers, models, and dates. The first run without `-start` exports all data, from the oldest entry. The newest entries follow in a later run, see the next point.
- **Corrections:** the phone still changes new entries. Data goes out when it is 48 hours older than the last backup of that device.
- **More than one phone:** without `mainDevices`, you get the data of all devices. With `mainDevices = [ "Pixel 9" ]`, the other devices only fill the time in which the main devices have no data.
- **A new phone** that restored the backup does not send the same data again.
- **Deleted entries and trips** are not in the files with new data.
- **`onNewFile` fails:** the state stays as it was, and the next run gives you the same data again. Your program must accept repeated data.

## Messages

| Exit status | Message | What to do |
| --- | --- | --- |
| 0 | `nothing new` | Nothing |
| 1 | `a new login is necessary` | [Log in](#log-in) again and replace the credentials |
| 1 | `wrong key or new key epoch` | The same |
| 1 | `backup has a missing newer block` | The download was not complete. Start it again. |
| 1 | `the -exec program failed` | Correct the program of `onNewFile`. The next run gives the same data again. |
| 1 | `no archived entries: run sync first` | Run `sync` |
| 0 | `monthly limit of N requests is reached` | Nothing. The next month continues. |
| 1 | `CAPTCHA`, `throttling` or `quota` | Google stopped the search for names. Try later, or use a longer `-delay`. |
| 1 | `the API key is refused` | Check the key, and that the Places API (New) is on |
| 1 | `N places are not resolved` | Temporary failures. A later run tries them again. |
| 3 | `the phone has sent no backup since ...` | Look at the [backup setting](#before-you-start) on the phone |

With status 3, new data was still written. The status only makes the problem visible.

In the service, `onNewFile` runs first, and a failed search for names does not stop the delivery of new data.

The log holds counts, dates, device models, and status codes. It never holds places, tokens, or keys.

## Example: Dawarich

Dawarich imports each file in its watched folder. The service runs as the user of Dawarich and moves the files there. The service can write only in its own folders, so name the watched folder:

```nix
{ pkgs, ... }:
{
  systemd.services.gmaps-timeline-sync.serviceConfig.ReadWritePaths = [
    "/var/lib/dawarich/imports/watched"
  ];

  services.gmaps-timeline-sync = {
    enable = true;
    credentialsFile = "/run/secrets/timeline";
    user = "dawarich";
    group = "dawarich";
    onNewFile = pkgs.writeShellScript "to-dawarich" ''
      exec mv "$1" /var/lib/dawarich/imports/watched/you@example.com/
    '';
  };
}
```

Dawarich does not import a point two times when place and time are the same.

## How it works

1. The master token gives an access token for one hour or more.
2. The program asks the Google service `GellerService/BatchSync` for the Timeline backup. It reads all pages. Google sends about 3.5 MB for each page.
3. The backup has blocks of 1,024 rows for each device. The program checks that no new block is missing.
4. It decrypts the blocks with AES-256-GCM and your key. Google sends only encrypted blocks. The program saves them in the archive before it applies a rule.
5. It decodes visits, activities, and paths, applies the rules above, and writes the file with mode `0600`.

Trips are in the full export and not in the daily files, because Google changes them while they continue. Entries that you deleted on the phone are only in the archive.

## Work of others

- **[arkenoi/timeline-export](https://github.com/arkenoi/timeline-export)** by Alex Smirnoff (MIT) is the base of this project. It showed how to get the token, the key, and the backup without a phone, and what the fields mean. The download, the decoder, the login, the names of places, the trips and movements, and the report of travel modes here are ports of its code. It also has a second way that reads the data from an Android container. That way gives the same data, and it is not part of this project.
- **[microG GmsCore](https://github.com/microg/GmsCore)** (Apache-2.0), [pull request 3331](https://github.com/microg/GmsCore/pull/3331): the description of the messages and of the encryption, on which `timeline-export` is based.
- **[gpsoauth](https://github.com/simon-weber/gpsoauth)** (MIT): the exchange of the tokens.
- **[Dawarich](https://github.com/Freika/dawarich)**: the reason for this project.

New here: the archive, the search for new data, the priority of devices, the checks for missing data, the Go program, and the NixOS and Home Manager modules.

## License

[MIT](LICENSE).
