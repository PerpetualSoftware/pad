#!/usr/bin/env python3
"""Check that PostgreSQL answers on a host port, the path the tests take.

No host pg_isready or container networking is needed, so the probe behaves
the same on a native Linux engine and on Docker Desktop.
"""

import socket
import struct
import sys


def main():
    if len(sys.argv) != 3:
        print("Usage: pg-ready.py <host> <port>", file=sys.stderr)
        return 2
    try:
        port = int(sys.argv[2])
    except ValueError:
        print("pg-ready: port must be an integer", file=sys.stderr)
        return 2

    try:
        with socket.create_connection((sys.argv[1], port), timeout=3) as conn:
            conn.sendall(struct.pack("!ii", 8, 80877103))
            response = conn.recv(1)
    except (OSError, OverflowError) as exc:
        print(f"pg-ready: {exc}", file=sys.stderr)
        return 1

    if response in (b"S", b"N"):
        return 0
    if not response:
        print("pg-ready: connection closed without a response", file=sys.stderr)
    else:
        print(f"pg-ready: unexpected response {response!r}", file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
