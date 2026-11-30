#!/usr/bin/env python3
"""Create a verified SQLite snapshot using SQLite's online backup API."""

from datetime import datetime, timedelta, timezone
import os
from pathlib import Path
import sqlite3
import tempfile

database = Path("/var/lib/aoe4hub/hub.sqlite")
destination = Path("/var/backups/aoe4hub")
destination.mkdir(mode=0o700, parents=True, exist_ok=True)
now = datetime.now(timezone.utc)
fd, temporary = tempfile.mkstemp(prefix=".sqlite-", dir=destination)
os.close(fd)
try:
    with sqlite3.connect(f"{database.as_uri()}?mode=ro", uri=True, timeout=15) as source:
        with sqlite3.connect(temporary) as snapshot:
            source.backup(snapshot, pages=256, sleep=0.1)
            if snapshot.execute("PRAGMA integrity_check").fetchone() != ("ok",):
                raise RuntimeError("SQLite snapshot integrity check failed")
            if snapshot.execute("PRAGMA foreign_key_check").fetchone():
                raise RuntimeError("SQLite snapshot has foreign key violations")
            with sqlite3.connect(":memory:") as restored:
                snapshot.backup(restored)
                for table in ("tournaments", "matches", "players"):
                    restored.execute(f"SELECT count(*) FROM {table}").fetchone()
    final = destination / now.strftime("hub-%Y%m%dT%H%M%SZ.sqlite")
    with open(temporary, "rb") as stream:
        os.fsync(stream.fileno())
    os.replace(temporary, final)
    directory_fd = os.open(destination, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(directory_fd)
    finally:
        os.close(directory_fd)
    expired = (now - timedelta(days=14)).timestamp()
    for previous in destination.glob("hub-????????T??????Z.sqlite"):
        if previous.is_file() and not previous.is_symlink() and previous.stat().st_mtime < expired:
            previous.unlink()
    print("Verified SQLite snapshot and in-memory restore", final.name)
finally:
    Path(temporary).unlink(missing_ok=True)
