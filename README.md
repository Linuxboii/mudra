# mudra

A small file integrity monitor: snapshot a directory as SHA-256 hashes, then find out what was added, removed, modified or re-permissioned.

## The name

*Mudra* (मुद्रा) is Sanskrit for a seal, stamp or signet: the mark that shows a document has not been opened or altered.

You seal a directory with `init`, and `check` tells you whether the seal is broken.

## Features

- `init` hashes every regular file (and symlink target, without following links) into a JSON baseline.
- `check` reports **added**, **removed**, **modified** (content hash changed) and **permission-changed** files.
- `watch` re-checks on an interval and prints a report only when the drift changes.
- Ignore globs: `*.log`, `cache/` (directories only), anchored paths like `build/out`, `**` across directories, and `!pattern` to re-include. Pass `-ignore` repeatedly or `-ignore-file`. Ignore rules are stored in the baseline so `check` uses the same ones. `.git/` is always ignored.
- Parallel hashing (one worker per CPU by default), streaming so large files are fine.
- `-json` output for scripts and SIEM ingestion.
- Exit code `1` on drift, `2` on usage/I/O errors, `0` when clean. Unreadable files are reported, not silently skipped.
- Single static binary, Go standard library only.

## Install

```sh
go install github.com/Linuxboii/mudra@latest
```

or

```sh
git clone https://github.com/Linuxboii/mudra
cd mudra
go build -o mudra .
```

## Usage

```sh
# seal /etc, skipping noisy files
sudo mudra init /etc -ignore 'mtab' -ignore '*.cache' -b /var/lib/mudra/etc.json

# later
sudo mudra check -b /var/lib/mudra/etc.json

# keep watching every 5 minutes
sudo mudra watch -b /var/lib/mudra/etc.json -interval 5m

# cron-friendly: mail only when something changed
mudra check -b etc.json -no-color || mail -s "integrity drift" root
```

Without `-b`, the baseline lives at `DIR/.mudra.json` and is excluded from its own scan. For real monitoring keep the baseline somewhere an attacker who can write `DIR` cannot (another host, read-only media), otherwise they can simply re-seal.

### Sample output

```
$ mudra init demo -ignore 'logs/'
baseline written: demo/.mudra.json (3 files, 7ms)

$ mudra check demo
OK     3 files checked: 0 added, 0 removed, 0 modified, 0 permission changes

$ # edit sshd_config, delete passwd, drop a new file, chmod a binary...
$ mudra check demo
  + added        bin/backdoor  (4 B)
  - removed      etc/passwd
  ~ modified     etc/sshd_config  (19 B -> 20 B, sha256 44c91857f34b -> e7be8a5b1805)
  ! permissions  bin/tool  (-rw-rw-rw- -> -r--r--r--)
DRIFT  3 files checked: 1 added, 1 removed, 1 modified, 1 permission changes
$ echo $?
1
```

`-json` gives:

```json
{
  "root": "/home/me/demo",
  "checked": "2026-11-27T08:59:58Z",
  "files": 3,
  "added": [
    { "path": "bin/backdoor", "kind": "added",
      "new": { "sha256": "...", "size": 4, "mode": "-rw-r--r--" } }
  ],
  "removed": [ ... ],
  "modified": [ ... ],
  "permissions": [ ... ],
  "errors": []
}
```

## Baseline format

```json
{
  "version": 1,
  "root": "/etc",
  "created": "2026-11-27T08:59:50Z",
  "algorithm": "sha256",
  "ignore": [".git/", "mtab"],
  "files": {
    "ssh/sshd_config": { "sha256": "44c9...", "size": 19, "mode": "-rw-r--r--" }
  }
}
```

## Tests

```sh
go vet ./...
go test ./...
```

## License

MIT - see [LICENSE](LICENSE).
