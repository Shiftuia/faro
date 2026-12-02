# 0031 Host boundaries come from explicit config

## Context
The first deployed run hit Git credentials, the user manager's executable search path, foreign broker events and an unnamed Unix owner.

## Decision
The configured trusted credential helper is the only Git credential source. Executables handed to systemd are absolute paths resolved and checked at startup. The first broker subscription starts at the head, and only events about Faro's own leases or admission-relevant host conditions are imported. The same-UID Unix peer acts as the configured owner actor.

## Why not the alternative
Inheriting the host's Git config, the manager's PATH or the broker's whole history makes a run depend on state Faro does not own and floods notifications.
