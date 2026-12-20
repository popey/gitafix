#!/usr/bin/env python3
"""Pull the newest verified Gitafix snapshot over SSH."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time

REMOTE = 'set -e; cd "$HOME/.local/share/gitafix/backups/daily" && '
NAME = re.compile(r"gitafix-\d{4}-\d{2}-\d{2}\.db")


def copy_snapshot(ssh, name, checksum, destination):
    with tempfile.TemporaryDirectory(dir=destination.parent) as tmp:
        archive = Path(tmp) / "backup.zst"
        with archive.open("wb") as stream:
            subprocess.run([*ssh, REMOTE + "zstd -q -c " + name], stdout=stream, check=True)
            os.fsync(stream.fileno())
        with subprocess.Popen(["zstd", "-dc", archive], stdout=subprocess.PIPE) as source:
            digest = hashlib.file_digest(source.stdout, "sha256")
            if source.wait() or digest.hexdigest() != checksum:
                raise RuntimeError("Snapshot checksum failed")
        archive.replace(destination)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("host")
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    directory = args.directory.resolve()
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if directory.stat().st_mode & 0o077:
        parser.error("The backup directory must be private")
    ssh = ["ssh", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oConnectTimeout=15",
           "-oServerAliveInterval=30", "-oServerAliveCountMax=3", "--", args.host]
    # Only request closed snapshots published by backup.sh, never the live database.
    query = REMOTE + """set -- gitafix-????-??-??.db
for f do :; done
test -f "$f" && stat -c %Y "$f" && sha256sum "$f"
"""
    timestamp, checksum, name = subprocess.check_output([*ssh, query], text=True).split()
    if not NAME.fullmatch(name) or not re.fullmatch(r"[a-f0-9]{64}", checksum):
        raise RuntimeError("Invalid snapshot metadata")
    if not -300 <= time.time() - int(timestamp) < 27 * 3600:
        raise RuntimeError("Remote snapshot is stale or dated in the future")
    target = directory / (name + ".zst")
    # The hourly retry timer also handles laptops that sleep overnight.
    if not target.exists() or not target.stat().st_size or target.stat().st_mtime != int(timestamp):
        copy_snapshot(ssh, name, checksum, target)
        os.utime(target, (int(timestamp), int(timestamp)))
        print("Copied and verified", name)
    if not target.stat().st_size:
        raise RuntimeError("Empty backup")
    subprocess.run([*ssh, REMOTE + f"touch -d @{int(timestamp)} ../offsite.ok"], check=True)
    snapshots = sorted(p for p in directory.glob("gitafix-*.db.zst") if NAME.fullmatch(p.stem))
    for old in snapshots[:-14]:
        old.unlink()


if __name__ == "__main__":
    main()
