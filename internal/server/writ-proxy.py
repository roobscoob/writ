#!/usr/bin/env python3
"""writ-proxy: an ssh ProxyCommand that reaches a writ outpost through the
writ server's relay, over HTTPS, and through an HTTP proxy if there is one
(HTTPS_PROXY). For agents that can't reach the tailnet, like a cloud sandbox.

    export WRIT_RELAY_TICKET=writ_relay_...    # from the approval
    ssh -o ProxyCommand="python3 writ-proxy.py <machine>" ... agent@<machine> 'command'

The relay only carries bytes: SSH runs end to end between you and the
outpost, which checks your certificate and records the session.

Standard library only.
"""
import base64
import hashlib
import os
import select
import socket
import ssl
import struct
import sys
from urllib.parse import unquote, urlsplit

SERVER = os.environ.get("WRIT_URL") or "{{PUBLIC_URL}}"
GUID = b"258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
OP_CONT, OP_TEXT, OP_BIN, OP_CLOSE, OP_PING, OP_PONG = 0x0, 0x1, 0x2, 0x8, 0x9, 0xA


def die(msg):
    sys.stderr.write("writ-proxy: %s\n" % msg)
    sys.exit(1)


def bypass_proxy(host):
    host = host.lower()
    for item in (os.environ.get("NO_PROXY") or os.environ.get("no_proxy") or "").split(","):
        item = item.strip().lower().lstrip("*").lstrip(".")
        if item and (host == item or host.endswith("." + item)):
            return True
    return False


def read_head(sock, what):
    buf = b""
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(4096)
        if not chunk:
            die("connection closed during the %s" % what)
        buf += chunk
        if len(buf) > 65536:
            die("%s response headers too long" % what)
    head, rest = buf.split(b"\r\n\r\n", 1)
    return head.decode("latin-1"), rest


def connect(u):
    tls = u.scheme in ("https", "wss")
    port = u.port or (443 if tls else 80)
    if tls:
        proxy = os.environ.get("HTTPS_PROXY") or os.environ.get("https_proxy")
    else:
        proxy = os.environ.get("HTTP_PROXY") or os.environ.get("http_proxy")
    if proxy and not bypass_proxy(u.hostname):
        p = urlsplit(proxy if "://" in proxy else "http://" + proxy)
        sock = socket.create_connection((p.hostname, p.port or 80), timeout=30)
        req = "CONNECT %s:%d HTTP/1.1\r\nHost: %s:%d\r\n" % (u.hostname, port, u.hostname, port)
        if p.username:
            cred = "%s:%s" % (unquote(p.username), unquote(p.password or ""))
            req += "Proxy-Authorization: Basic %s\r\n" % base64.b64encode(cred.encode()).decode()
        sock.sendall((req + "\r\n").encode())
        head, _ = read_head(sock, "proxy CONNECT")
        status = head.split("\r\n", 1)[0]
        parts = status.split(" ", 2)
        if len(parts) < 2 or parts[1] != "200":
            die("the proxy refused %s:%d: %s" % (u.hostname, port, status))
    else:
        sock = socket.create_connection((u.hostname, port), timeout=30)
    if tls:
        ctx = ssl.create_default_context()
        # A sandbox's intercepting proxy signs with its own CA.
        for f in (os.environ.get("SSL_CERT_FILE"), "/etc/ssl/certs/ca-certificates.crt"):
            if f and os.path.exists(f):
                try:
                    ctx.load_verify_locations(cafile=f)
                except (ssl.SSLError, OSError):
                    pass
        sock = ctx.wrap_socket(sock, server_hostname=u.hostname)
    return sock, port


def handshake(sock, u, port, ticket):
    key = base64.b64encode(os.urandom(16)).decode()
    path = (u.path or "/") + ("?" + u.query if u.query else "")
    host = u.hostname if port in (80, 443) else "%s:%d" % (u.hostname, port)
    sock.sendall((
        "GET %s HTTP/1.1\r\n"
        "Host: %s\r\n"
        "Upgrade: websocket\r\n"
        "Connection: Upgrade\r\n"
        "Sec-WebSocket-Key: %s\r\n"
        "Sec-WebSocket-Version: 13\r\n"
        "Authorization: Bearer %s\r\n"
        "User-Agent: writ-proxy\r\n"
        "\r\n" % (path, host, key, ticket)).encode())
    head, rest = read_head(sock, "WebSocket handshake")
    lines = head.split("\r\n")
    parts = lines[0].split(" ", 2)
    if len(parts) < 2 or parts[1] != "101":
        body = rest
        try:
            sock.settimeout(2)
            body += sock.recv(4096)
        except (OSError, ssl.SSLError):
            pass
        die("%s %s" % (lines[0], body.decode("utf-8", "replace").strip()[:500]))
    headers = {}
    for line in lines[1:]:
        k, _, v = line.partition(":")
        headers[k.strip().lower()] = v.strip()
    want = base64.b64encode(hashlib.sha1(key.encode() + GUID).digest()).decode()
    if headers.get("sec-websocket-accept") != want:
        die("bad Sec-WebSocket-Accept from the server")
    return bytearray(rest)


def masked(data, mask):
    if not data:
        return b""
    n = len(data)
    m = (mask * (n // 4 + 1))[:n]
    return (int.from_bytes(data, "big") ^ int.from_bytes(m, "big")).to_bytes(n, "big")


def frame(opcode, payload=b""):
    """A client frame: final, masked."""
    mask = os.urandom(4)
    n = len(payload)
    if n < 126:
        head = struct.pack("!BB", 0x80 | opcode, 0x80 | n)
    elif n < 65536:
        head = struct.pack("!BBH", 0x80 | opcode, 0x80 | 126, n)
    else:
        head = struct.pack("!BBQ", 0x80 | opcode, 0x80 | 127, n)
    return head + mask + masked(payload, mask)


def write_all(fd, data):
    view = memoryview(data)
    while view:
        n = os.write(fd, view)
        view = view[n:]


def drain(buf, sock, out):
    """Handles every whole frame in buf. True once the server has closed."""
    while len(buf) >= 2:
        op = buf[0] & 0x0F
        n = buf[1] & 0x7F
        i = 2
        if n == 126:
            if len(buf) < 4:
                return False
            n = struct.unpack("!H", bytes(buf[2:4]))[0]
            i = 4
        elif n == 127:
            if len(buf) < 10:
                return False
            n = struct.unpack("!Q", bytes(buf[2:10]))[0]
            i = 10
        mask = None
        if buf[1] & 0x80:
            if len(buf) < i + 4:
                return False
            mask = bytes(buf[i:i + 4])
            i += 4
        if len(buf) < i + n:
            return False
        payload = bytes(buf[i:i + n])
        del buf[:i + n]
        if mask:
            payload = masked(payload, mask)
        if op in (OP_CONT, OP_TEXT, OP_BIN):
            write_all(out, payload)
        elif op == OP_PING:
            sock.sendall(frame(OP_PONG, payload))
        elif op == OP_CLOSE:
            try:
                sock.sendall(frame(OP_CLOSE, payload[:2]))
            except OSError:
                pass
            if len(payload) > 2:
                sys.stderr.write("writ-proxy: closed: %s\n" % payload[2:].decode("utf-8", "replace"))
            return True
    return False


def main():
    if len(sys.argv) != 2:
        die("usage: writ-proxy.py MACHINE  (with WRIT_RELAY_TICKET set)")
    ticket = os.environ.get("WRIT_RELAY_TICKET", "").strip()
    if not ticket:
        die("WRIT_RELAY_TICKET isn't set; it's in the approval from check_ssh_request")
    if "{{" in SERVER:
        die("no server URL; set WRIT_URL")
    u = urlsplit(SERVER.rstrip("/") + "/ssh/" + sys.argv[1])
    sock, port = connect(u)
    buf = handshake(sock, u, port, ticket)
    sock.settimeout(None)

    stdin, stdout = sys.stdin.fileno(), sys.stdout.fileno()
    stdin_open = True
    # One thread: a TLS socket mustn't be read and written from two at once.
    while True:
        if drain(buf, sock, stdout):
            return
        if isinstance(sock, ssl.SSLSocket) and sock.pending():
            ready = [sock]
        else:
            watch = [sock] + ([stdin] if stdin_open else [])
            ready, _, _ = select.select(watch, [], [], None if stdin_open else 10)
            if not ready:
                return  # ssh is done and the server never closed
        if sock in ready:
            data = sock.recv(65536)
            if not data:
                return
            buf += data
        if stdin_open and stdin in ready:
            data = os.read(stdin, 65536)
            if data:
                sock.sendall(frame(OP_BIN, data))
            else:
                # ssh closed its side: close the WebSocket, then wait for the
                # server to close back.
                stdin_open = False
                sock.sendall(frame(OP_CLOSE, struct.pack("!H", 1000)))


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
    except (OSError, ssl.SSLError) as e:
        die(str(e))
