#!/usr/bin/env python3
"""分配 N 个互不冲突的本机空闲 TCP 端口（默认 1 个），逐行打印到 stdout。"""

import socket
import sys


def main() -> None:
    count = int(sys.argv[1]) if len(sys.argv) > 1 else 1
    if count < 1 or count > 64:
        raise SystemExit(f"端口数量须在 1..64 之间，收到 {count}")

    sockets: list[socket.socket] = []
    ports: list[int] = []
    try:
        for _ in range(count):
            sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            sock.bind(("127.0.0.1", 0))
            sockets.append(sock)
            ports.append(sock.getsockname()[1])
    finally:
        for sock in sockets:
            sock.close()

    for port in ports:
        print(port)


if __name__ == "__main__":
    main()
