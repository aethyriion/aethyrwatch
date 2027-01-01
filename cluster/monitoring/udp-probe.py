# Asks each game server's UDP port what a joining player's launcher asks first: a route probe of 16 bytes, "OWROUTE", "1", a
# measure's number and the probe's index, which the server sends back with "2" in place of the "1"
# (server/internal/gameroute/gameroute.go, and Start in server/internal/game/server/server.go). Nobody is signed in and no match
# is touched. Every request for /metrics asks again, so VictoriaMetrics decides how often.
#
# TARGETS: "chicago=play.aethyrwatch.gg:13730", more of them after commas.
import http.server
import os
import select
import socket
import struct
import time

PROBES = 3  # one lost datagram is no outage
WAIT = 2.0  # seconds for an answer
measure = int(time.time()) & 0xFFFFFFFF


def targets():
    for entry in os.environ["TARGETS"].split(","):
        server, address = entry.strip().split("=")
        host, port = address.rsplit(":", 1)
        yield server, host, int(port)


def ask(host, port):
    """Seconds until the first answer, or None."""
    global measure
    measure = (measure + 1) & 0xFFFFFFFF
    sent = {}
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.connect((socket.gethostbyname(host), port))  # only this address's datagrams arrive
        s.setblocking(False)
        for index in range(PROBES):
            probe = b"OWROUTE1" + struct.pack(">II", measure, index)
            sent[b"OWROUTE2" + probe[8:]] = time.monotonic()
            s.send(probe)
        end = time.monotonic() + WAIT
        while (left := end - time.monotonic()) > 0:
            if not select.select([s], [], [], left)[0]:
                break
            try:
                answer = s.recv(64)
            except OSError:  # port unreachable
                return None
            if answer in sent:
                return time.monotonic() - sent[answer]
    return None


def metrics():
    lines = ["# TYPE probe_success gauge", "# TYPE probe_duration_seconds gauge"]
    for server, host, port in targets():
        try:
            took = ask(host, port)
        except OSError:  # the name does not resolve, no route
            took = None
        labels = '{server="%s",check="game"}' % server
        lines.append("probe_success%s %d" % (labels, took is not None))
        if took is not None:
            lines.append("probe_duration_seconds%s %.6f" % (labels, took))
    return "\n".join(lines) + "\n"


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            body = b"ok\n"
        elif self.path == "/metrics":
            body = metrics().encode()
        else:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):  # a line for every scrape says nothing
        pass


if __name__ == "__main__":
    list(targets())  # a wrong TARGETS stops the start, not the first scrape
    http.server.HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "9116"))), Handler).serve_forever()
