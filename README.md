# gmaps-timeline-sync

[![License: MIT](https://img.shields.io/badge/License-MIT-0891b2.svg)](LICENSE)

For years, Google Maps kept a diary for you: where you were, how you got there, how long you stayed. You could open it in a browser and leaf through your own past. Then, in 2024, the diary moved. The website lost it, and today the Timeline lives on your phone.

Why would Google give away one of the richest collections of location data in the world? Officially, to give you more control over your data. But many people suspected another reason. That collection had become very popular with the police. Subpoenas and warrants kept arriving, some of them asking not about one suspect, but about everybody who had been near a certain place at a certain time. Google, so the speculation goes, got tired of it, and found the best possible way to refuse: *not to have the records in the first place*. As long as the diary was in the cloud, Google could read it, and so it could be made to hand it over. On your phone, Google cannot read it. What you do not have, nobody can demand from you.

If that was the reason, it was a good one, and your privacy won. But there is a price, and you are the one who pays it.

The only original of your diary is now in your pocket, in a thing that falls into water, gets stolen, and is replaced every few years. If the phone is gone, one copy is left: the encrypted backup that the phone sends to Google, if you ever switched it on. Google keeps it without being able to read it. And that copy hangs on a single thread, your Google account. If the account is disabled or blocked one day, by mistake or by an algorithm that nobody can explain to you, the backup is behind a door that no longer opens. Phone gone, account gone, and fifteen years of your life are gone too. There is no one to call. Nobody else ever had them; that was the whole idea.

You could protect yourself: pick up the phone, find the export button, move the file to a safe place. And do it again next week, and the week after. You will not do that. Nobody does.

`gmaps-timeline-sync` does it for you. Each night it fetches the backup, decrypts it on your own machine, puts everything into an archive that never forgets, and writes down what is new since yesterday. You log in once. After that, your diary exists in a place that belongs to you, and neither a lost phone nor a closed account can take it away.

This is the story of how to set it up, and of what happens afterwards.

> [!IMPORTANT]
> This project has no connection with Google. The protocol is not documented, and Google can change it at any time. Use it only for your own account.

## It starts on the phone

There is nothing to fetch if the phone does not send anything. So take it out one last time: open Google Maps, tap your picture, then **Timeline**, then the cloud symbol, and switch **Backup** on. The phone sends the backup when it finds the time, mostly on Wi-Fi, so do not expect it within the next minute.

While you wait, make sure that the computer in front of you has Chromium or Chrome. You need it one time, for the login. It does not have to be the computer that does the work later.

## You log in once

```bash
nix run github:bogorad/gmaps-timeline-sync#gmaps-timeline-login -- \
  --start-browser chromium --out credentials.json
```

A browser window opens with a fresh, empty profile. Sign in to Google as you always do. If Google shows its terms, accept them. Then a second page appears and asks for your password again. This is not a mistake: the first page tells Google who you are, and the second one hands over the key that opens your Timeline. You type the password only into Google's own pages. The program never asks for it. Do this on a computer that only you use: while the browser is open, another user of the same machine could connect to it.

When both are done, the browser closes, its profile is deleted, and `credentials.json` is on your disk, readable only by you. Take your time, but not too much: the program waits ten minutes for each step. The file holds four things: your address, a device number that the program made up, a *master token*, and the key.

> [!CAUTION]
> **Treat this file like your Google password.** The master token opens much more of your account than the Timeline. Never put it into Git or into the Nix store without encryption.

If you prefer a browser that already runs with remote debugging, use `--port 9222` in place of `--start-browser`. If Google does not tell the program your address, add `--email you@example.com`. And an existing file is only replaced when you say `--force`.

## You put the secret away

The file should not stay where it is. Where it goes depends on how you already keep your secrets. All these ways end at the same place: one setting, `credentialsFile`, with the path of a file that the service can read.

Better still, let the credentials never touch the disk at all. With `--stdout` the login writes them into a pipe, and refuses to write them to a terminal.

**If you use sops-nix**, encrypt them straight into your configuration:

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | sops encrypt --filename-override secrets/timeline.json \
      --input-type json --output-type json /dev/stdin > secrets/timeline.json
```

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

**If you use agenix**, it looks much the same:

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | age --encrypt --recipient 'age1...' --output secrets/timeline.age
```

```nix
{ config, ... }:
{
  age.secrets.timeline.file = ./secrets/timeline.age;
  services.gmaps-timeline-sync.credentialsFile = config.age.secrets.timeline.path;
}
```

Both Nix fragments are the same for NixOS and for Home Manager, as long as you have loaded the matching module of sops-nix or agenix.

**If you want no extra tool**, systemd can lock the file to one machine. On NixOS:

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

In Home Manager, the same works for your own user:

```bash
gmaps-timeline-login --start-browser chromium --stdout \
  | systemd-creds encrypt --user --uid=self --name=credentials - ~/.config/gmaps-timeline-sync.cred
```

```nix
{ config, ... }:
{
  services.gmaps-timeline-sync = {
    credentialsFile = "${config.home.homeDirectory}/.config/gmaps-timeline-sync.cred";
    credentialsEncrypted = true;
  };
}
```

**And if you only want to try it**, a plain file is enough. Keep it for yourself, and preferably on an encrypted disk:

```bash
sudo install -m 0600 -o root credentials.json /etc/gmaps-timeline-sync.json   # NixOS
install -m 0600 credentials.json ~/.config/gmaps-timeline-sync.json           # Home Manager
```

Write the path as a string, in quotes. Without them, Nix copies the file into its store, where every user can read it. The module refuses such a path. And whichever way you chose: delete the `credentials.json` that you no longer need.

## You switch it on

On **NixOS**, add the flake and four lines:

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

With **Home Manager**, hand the inputs of your flake over with `extraSpecialArgs = { inherit inputs; }` (or `home-manager.extraSpecialArgs` when it runs as a part of NixOS), and then:

```nix
{ config, inputs, ... }:
{
  imports = [ inputs.gmaps-timeline-sync.homeModules.default ];

  services.gmaps-timeline-sync = {
    enable = true;
    credentialsFile = "${config.home.homeDirectory}/.config/gmaps-timeline-sync.json";
  };
}
```

You probably do not want to wait until tomorrow morning to see if it works:

```bash
sudo systemctl start gmaps-timeline-sync      # Home Manager: systemctl --user start ...
journalctl -u gmaps-timeline-sync             # Home Manager: journalctl --user -u ...
```

The journal lists every phone that the backup knows, how many entries it has, and the date of the newest one. If your old phones show up there, you are looking at your diary again.

From now on the service wakes up each day at about 05:30 (`systemctl list-timers gmaps-timeline-sync` shows when). On NixOS it has its own user and lives in `/var/lib/gmaps-timeline-sync`. Only root and that user can read the files there, so look at them with `sudo`, or let the service run as you with `user` and `group`. In Home Manager it is yours and lives in `~/.local/state/gmaps-timeline-sync`. There it also runs only while you are logged in; on a server, `loginctl enable-linger "$USER"` lets it run always.

**No Nix modules?** The program works on its own as well. Build it with `go build`, or let Nix run it for you, and call it from cron or anything else. The login needs only Node 24:

```bash
./gmaps-timeline-login --start-browser chromium --out credentials.json
./gmaps-timeline-sync sync -credentials credentials.json -state-dir data
./gmaps-timeline-sync export -state-dir data -o Timeline-full.json
```

## What happens at night

Each run asks Google for the complete backup, not only for a part of it. Before the program thinks about anything, it saves what came. This is the **archive**, and it is the reason why this project exists. It holds every phone, every trip, entries that you deleted, and even fields that nobody understands yet. If one day somebody finds out what they mean, you already have them. Something that is already in the archive is not saved again, so it grows slowly. And nothing is ever removed from it, also not when Google or the phone forgets it, for example because an automatic deletion of the Timeline is on.

So if you back up one directory of this whole story, make it the state directory.

Only then does the program ask: *what is new?* The answer goes into a small JSON file in the folder `out`, in the same format as the export of the phone (`semanticSegments`), so other programs can read it.

"New" needs a little care, because a phone changes its mind. A visit that is still going on looks shorter than it will be tomorrow. For this reason, entries wait until they are 48 hours older than the last backup of that phone. If no backup comes any more, they go out after 14 days anyway. The first run gives you everything up to that point, back to the oldest entry, or only what came after `startDate` if you set it.

Your life with several phones is also in there. Normally you get the data of all of them. If two phones travelled with you and only one of them should tell the story, name it: with `mainDevices = [ "Pixel 9" ]`, the others only fill the hours about which the main phone knows nothing. While the main phone is silent, the news of the others waits for it, but at most 14 days. And when you buy a new phone and restore the backup, the old entries come along, but they are not delivered a second time.

Deleted entries, trips and the names of places are not in the daily files. A trip changes until you are home again, and names come later. You find both in the full export.

## The whole story in one file

After each successful run, the service also writes `Timeline-full.json`. The daily file is a page; this is the book. It is made only from the archive, so you can make it again at any time, without Google.

You find in it all visits, movements and paths, each visit with Google's exact place number, the kind of place, and how sure Google was. The program adds two chapters of its own. **`trips`** tells each journey with its dates, destination, a description in one line, the stops, the kilometres by means of transport, the places where you spent most time, and the GPS track. **`movements`** tells how you got from one place to the next: from where, to where, by what, how far, how fast, and along which track.

Sometimes the phone corrects itself and replaces an entry with a better one. The export then shows only the better one. An entry that just disappeared, without another one in its place, stays in the book. If you want to see everything, use `export -include-deleted`: then you also get what you deleted (marked `"deleted": true`) and what was replaced (`"superseded": true`).

If you do not need this file, set `fullExport = false`. The archive does not care.

## Places get their names

One thing is missing in the backup: names. Google sends a number for each place, not "the café at the corner". The number is exact, down to the building, so there is no reason to guess from coordinates. You only have to ask, and Google answers through its Places API.

For this you need an API key. Make a project in the Google Cloud console, switch on **Places API (New)**, create a key, and restrict it to this one API. Google wants a billing account for it, which sounds more expensive than it is: at the time of writing (December 2026), the first 5,000 searches of this kind in each month are free, and the program stops by itself at 4,900 (`-monthly-limit`). If you want to sleep even better, set a daily quota in the console too.

Give the key to the service, again as a path outside the store:

```nix
{
  services.gmaps-timeline-sync.placesApiKeyFile = "/run/secrets/places-api-key";
}
```

From then on, visits in the full export have a name, an address, a town, a country and a category, and the export tells you when a place has closed. **Each place is asked about once in its life.** The answer stays, also when it is "there is no such place". Only when something went wrong on the way, such as a lost connection or a used-up quota, does the program try again in a later run.

This is the only moment when the program tells Google something: place numbers that came from Google in the first place. You should know that Google's terms limit how long you may keep names and addresses from this API. The program keeps them. Whether you want that is your decision; without a key, nothing is asked and nothing is kept.

## Passing the news on

A folder with JSON files is nice, but you may want a map. Set `onNewFile`, and the service starts your program with the path of each new file:

```nix
{ pkgs, ... }:
{
  # The service can write only in its own folders. Name the one it needs.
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

This is how the data reaches [Dawarich](https://github.com/Freika/dawarich), a map of your life on your own server, and the program for which all this was written. The service runs as the user of Dawarich and drops each file into its watched folder.

When your program ends with status 0, the news counts as delivered. When it fails, nothing is ticked off, and the next run brings the same data again. So your program must be able to see something twice. Dawarich can: it skips a point with the same place and time.

The names of places and the full export come after the delivery. If one of them fails, the service shows a failure, but the news is not delivered twice.

## When something goes wrong

Most days, the journal ends with `nothing new` or with a few numbers, and you never look. On the other days, the program would rather fail loudly than lose something quietly.

**The phone fell silent.** After seven days without a new backup, the service fails with status 3 and tells you the date of the last one. Look at the backup switch on the phone. Whatever was new before that was still delivered.

**The door is closed.** `a new login is necessary` or `wrong key or new key epoch` means that Google no longer accepts your credentials. This happens when you change your password, when you remove the device from your account, or when Google changes the key of the Timeline. Log in again and replace the file. Until then, there is nothing to renew: the master token has no end date, and the short-lived access tokens are fetched fresh in each run and never saved.

**A page is missing.** `backup has a missing newer block` means that the download was not complete. Nothing was ticked off. Start the service again.

**Your own program failed.** `the -exec program failed` is about `onNewFile`. Correct it, and the next run tries again.

**The names stop.** At `monthly limit of N requests is reached`, just wait for the next month. If `the API key is refused`, check the key and that Places API (New) is on. If some places `are not resolved`, a later run asks again. And when Google gives `an unclear answer` about a place, the program leaves it alone until next month; if it gets nothing but such answers, it stops, because then something else is wrong.

Apart from status 3, every failure ends with status 1. Success is 0. The journal contains numbers, dates and phone models, but never a place, a token or a key.

**And if you want it to end?** Delete the credentials, but do not stop there, because a copy would still work. Change your Google password, or remove the session at <https://myaccount.google.com/device-activity>. The archive is yours and stays.

## All the switches

You need only the first two. The others have sensible values.

| Module | Program | Default | Meaning |
| --- | --- | --- | --- |
| `enable` | | `false` | Service and timer |
| `credentialsFile` | `sync -credentials` | *necessary* | Path of the credentials, outside the Nix store |
| `credentialsEncrypted` | | `false` | The file was made with `systemd-creds encrypt` |
| `package` | | this flake | The program |
| | `-state-dir` | *necessary* | Archive, state, and names of places. The modules set it. |
| `outputDir` | `sync -out-dir` | `out` in the state directory | Folder for new data and the full export |
| `startDate` | `sync -start` | none | First run: only data after this time, such as `2025-01-01T00:00:00Z` |
| `mainDevices` | `sync -main-device` | none | Beginning of the model names that have priority |
| `staleAfter` | `sync -stale-after` | `168h` | Fail when the newest data is older. In hours |
| `onNewFile` | `sync -exec` | none | Program to start with each new file |
| `fullExport` | `export -o` | `true` | Write `Timeline-full.json` after each run |
| | `export -include-deleted` | off | Also deleted and replaced entries |
| `placesApiKeyFile` | `places -api-key-file` | none | API key. Without it, no names |
| | `places -monthly-limit` | `4900` | Most requests in one calendar month (Pacific time) |
| `onCalendar` | | `*-*-* 05:30:00` | Time of the daily run |
| `randomizedDelaySec` | | `20min` | Random delay |
| `user`, `group` | | own user | NixOS only |

If `outputDir` is in somebody's home directory, let the service run as that person, with `user` and `group`.

The login has its own: `--start-browser PROGRAM` or `--port NUMBER`, `--out FILE` or `--stdout`, `--email ADDRESS`, and `--force`.

## Behind the curtain

For the curious: the master token is exchanged for an access token that lives for an hour or two. With it, the program calls the same service that Google's own software on the phone uses, `GellerService/BatchSync`, and reads page after page, about 3.5 MB each. Google does not say if pages are missing. But the entries come in numbered blocks of 1,024 for each phone, so the program can count, and it notices a gap.

Each block is encrypted with AES-256-GCM. Google delivers it, but the key came to you on that second login page, and the decryption happens on your machine. Inside is a protobuf message for each visit, movement, path and trip.

The main program is written in Go and uses only the standard library. The login is a single JavaScript file for Node 24, because it talks to a browser. All files are written with mode `0600`.

## On whose shoulders

This project did not find the way. It followed it.

[**arkenoi/timeline-export**](https://github.com/arkenoi/timeline-export) by Alex Smirnoff (MIT) showed how to get the token, the key and the backup without a phone, and worked out what the fields mean. The download, the decoder, the login, the names of places, and the trips and movements here are ports of its Python code. It can also do things that this project leaves out on purpose: an SQLite database as on the phone, names of places through a browser without an API key, a report about your means of transport, and the way through a real Android system. If you need one of these, go there.

It stands on the work of [**microG GmsCore**](https://github.com/microg/GmsCore) (Apache-2.0), where [pull request 3331](https://github.com/microg/GmsCore/pull/3331) describes the messages and the encryption. And [**gpsoauth**](https://github.com/simon-weber/gpsoauth) (MIT) shows how the tokens are exchanged.

One thing is told differently here: the numbers for means of transport. A ride by bus, train, tram or underground has its own name in this project, and is not a "passenger vehicle".

New here are the archive, the search for what is new, the rule for several phones, the check for missing pages, and the modules for NixOS and Home Manager.

## License

[MIT](LICENSE). Take it, and keep your diary.
