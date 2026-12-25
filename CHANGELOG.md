# Changelog

## 0.1.0

- Download and archive the user's own encrypted Timeline backup. The archive keeps all that Google sends.
- Write the new data of each run in the format of the phone export.
- Export from the archive: all visits, movements, paths and trips in one JSON file.
- Find names of places with the Places API, with a cache and a monthly limit.
- Browser login, NixOS and Home Manager modules, and tests.

Differences to timeline-export:

- The names of the activity types: `odlh_export.py` names some type codes wrong, for example bus and train rides are "in passenger vehicle" and ferries are "cycling". The names here are: 0 unknown, 2 walking, 3 cycling, 4 in vehicle, 5 flying, 6 running, 7 in bus, 8 in train, 9 in subway, 10 in tram, 11 in ferry, 29 in passenger vehicle, 30 motorcycling, 31 sailing (probable), 36 in vehicle (probable). Other codes are `code_N`. `typeCode` is the same. The words in `description` follow the names.
