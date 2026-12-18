import os, socket, socketserver, threading, sys, paramiko, select

HOST = os.environ.get("RHOST", "10.58.34.75")
USER = os.environ.get("RUSER", "mayong")
PW = os.environ.get("RPW", "")
PORT = int(os.environ.get("PROXY_PORT", "8899"))

ssh = paramiko.SSHClient()
ssh.set_missing_host_key_policy(paramiko.AutoAddPolicy())
ssh.connect(HOST, username=USER, password=PW, timeout=25, banner_timeout=40, auth_timeout=40)
transport = ssh.get_transport()

def pump(a, b):
    socks = [a, b]
    try:
        while True:
            r, _, _ = select.select(socks, [], [], 60)
            if not r:
                continue
            for s in r:
                other = b if s is a else a
                data = s.recv(65536)
                if not data:
                    return
                other.sendall(data)
    except Exception:
        pass
    finally:
        for s in socks:
            try: s.close()
            except Exception: pass

class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        first = self.request.recv(65535)
        if not first:
            return
        line = first.split(b"\r\n")[0].decode("latin1")
        parts = line.split()
        if len(parts) < 2 or parts[0].upper() != "CONNECT":
            self.request.sendall(b"HTTP/1.1 405 Method Not Allowed\r\n\r\n")
            return
        target = parts[1].split(":")[0]
        port = int(parts[1].split(":")[1]) if ":" in parts[1] else 443
        try:
            chan = transport.open_channel("direct-tcpip", (target, port), ("127.0.0.1", 0))
        except Exception as e:
            self.request.sendall(("HTTP/1.1 502 Bad Gateway\r\n\r\n" + str(e)).encode())
            return
        self.request.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
        self.request.sendall(first.split(b"\r\n\r\n", 1)[1] if b"\r\n\r\n" in first else b"")
        threading.Thread(target=pump, args=(self.request, chan), daemon=True).start()
        pump(self.request, chan)

class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True

srv = Server(("127.0.0.1", PORT), Handler)
print("proxy listening on 127.0.0.1:%d" % PORT, flush=True)
srv.serve_forever()
