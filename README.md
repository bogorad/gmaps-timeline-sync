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

> [!WARNING]
> **Status: in development.** The code is not in this repository yet. This document shows how it will work, and it can still change.

> [!IMPORTANT]
> This project has no connection with Google. The protocol is not documented, and Google can change it at any time. Use it only for your own account.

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
  | jq '{credentials: tojson}' \
  | sops encrypt --filename-override secrets/timeline.yaml \
      --input-type json --output-type yaml /dev/stdin > secrets/timeline.yaml
```

The plain values go only through the pipe. They are never on the disk.

NixOS:

```nix
{ config, ... }:
{
  sops.secrets.timeline = {
    sopsFile = ./secrets/timeline.yaml;
    key = "credentials";
  };
  services.gmaps-timeline-sync.credentialsFile = config.sops.secrets.timeline.path;
}
```

Home Manager, with the Home Manager module of sops-nix: the same text.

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

Home Manager, with the Home Manager module of agenix: the same text.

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

Home Manager: use `systemd-creds encrypt --user --uid=self --name=credentials - ~/.config/gmaps-timeline-sync.cred` without `sudo`, and give the absolute path of that file.

### Plain file

```bash
sudo install -m 0600 -o root credentials.json /etc/gmaps-timeline-sync.json   # NixOS
install -m 0600 credentials.json ~/.config/gmaps-timeline-sync.json           # Home Manager
```

Then set `credentialsFile` to the absolute path **in quotes**. A path without quotes would copy the file into the Nix store, where all users can read it. The module refuses a path in the store.

### How long they work

| Item | Life | Renewal |
| --- | --- | --- |
| Access token | 1 to 2 hours | Automatic, in each run. It is not stored. |
| Master token | Google gives no end date | Not necessary |
| Timeline key | Until Google changes it | A new login |

You need a new login after a change of the Google password, after you removed the access, or after a change of the key. The program tells you.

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

```bash
gmaps-timeline-sync status -credentials credentials.json
gmaps-timeline-sync sync -credentials credentials.json -state-dir data
gmaps-timeline-sync places -state-dir data -method api -api-key-file key.txt
gmaps-timeline-sync export -state-dir data -format full -o Timeline-full.json
gmaps-timeline-sync report -state-dir data
```

| Command | What it does | Needs Google |
| --- | --- | --- |
| `sync` | Download, archive, and write the new data | Yes |
| `status` | Show the devices and their newest date. It writes nothing. | Yes |
| `places` | Find names, addresses and categories of new places | Yes |
| `export` | Make a full file from the archive | No |
| `report` | Show the travel modes | No |

## Options

| Module option | Program option | Default | Meaning |
| --- | --- | --- | --- |
| `enable` | | `false` | Service and timer |
| `package` | | this flake | The program |
| `credentialsFile` | `-credentials` | *(necessary)* | Path of the credentials, outside the Nix store |
| `credentialsEncrypted` | | `false` | The file comes from `systemd-creds encrypt` |
| | `-state-dir` | the state directory | Archive, state, and cache of places |
| `outputDir` | `-out-dir` | in the state directory | Folder for the files with new data |
| `fullExport` | | `true` | Make `Timeline-full.json` again after each run with new data |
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

## What it saves

The archive is the safe place for your data. **No rule and no option leaves something out of it:** all devices, trips, deleted entries, and fields that nobody knows yet. The daily files and the exports are made from it, and you can make them again at any time without Google.

| Export | Command | Content |
| --- | --- | --- |
| Phone format | `export -format segments` | All visits, activities, paths and trips, with `placeId`, `featureId`, place type, probability, and confirmed visits |
| Full | `export -format full` | The same, plus names of places, `trips[]` and `movements[]` |
| SQLite | `export -format sqlite` | Table `semantic_segment_table`, as on an Android phone (`odlh-storage.db`) |

- `trips[]`: dates, destination, a description in one line, stops, kilometres for each travel mode, most important places, and the full GPS track.
- `movements[]`: travel mode, speed, distance, duration, from place, to place, a description, and the GPS track.
- Deleted entries are in the archive. An export has them only with `-include-deleted`.
- `-main-device` has no effect on the archive and on the exports, only on the files with new data.

Make a backup of the state directory. Google can delete old data, for example with the automatic deletion of the Timeline.

## Names of places

The backup has no names, only the exact place number of Google for each visit. `places` finds the name, the address and the category for this number. It never guesses from coordinates. Each place is searched only one time and stays in a cache.

- **`api`:** the Places API (New) of Google. Fast and official. It needs an API key, and Google can charge money for many places.
- **`browser`:** opens the public page of each place in Chromium, slowly, one after the other. It needs no key. Thousands of places take many hours. An interrupted search continues later. It is your task to obey the terms of Google.

If a place is closed or merged into another one, the result says so.

## Travel modes

```bash
gmaps-timeline-sync report -state-dir data           # kilometres, time and number for each mode
gmaps-timeline-sync report -state-dir data -trips    # also for each trip
gmaps-timeline-sync report -state-dir data -json     # for programs
```

It also shows the longest journeys and movements with a speed that does not agree with their mode.

## How it finds new data

- **Each run downloads the full backup.** Blocks that are already in the archive are not saved again. A small state file holds device numbers, models, and dates.
- **Corrections:** the phone still changes new entries. Data goes out when it is 48 hours older than the last backup of that device.
- **More than one phone:** without `mainDevices`, you get the data of all devices. With `mainDevices = [ "Pixel 9" ]`, the other devices only fill the time in which the main devices have no data.
- **A new phone** that restored the backup does not send the same data again.
- **`onNewFile` fails:** the state stays as it was, and the next run gives you the same data again. Your program must accept repeated data.

## Messages

| Exit status | Message | What to do |
| --- | --- | --- |
| 0 | `nothing new` | Nothing |
| 1 | `a new login is necessary` | [Log in](#log-in) again and replace the credentials |
| 1 | `wrong key or new key epoch` | The same |
| 1 | `backup has a missing newer block` | The download was not complete. Start it again. |
| 3 | `the phone has sent no backup since ...` | Look at the [backup setting](#before-you-start) on the phone |

With status 3, new data was still written. The status only makes the problem visible.

The log holds counts, dates, device models, and status codes. It never holds places, tokens, or keys.

## Example: Dawarich

Dawarich imports each file in its watched folder. The service runs as the user of Dawarich and moves the files there:

```nix
{ pkgs, ... }:
{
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
4. It decrypts the blocks with AES-256-GCM and your key. Google sends only encrypted blocks.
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
