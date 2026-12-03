"""A stand-in shrooms-agent on a unix socket, for core_check (ADR-084).

Speaks the part of the agent API the document chat uses: the session list,
making and deleting a session, a message, an interrupt, a session's event
stream, and the peer list. A message is answered the way Claude Code's turn
streams: pieces of text, a web search, more text, the result. A message
asking for a JSON schema is answered with JSON.

Usage: fake_agent.py SOCKET LOG
LOG gets one line per request that changed something, for the check to read.
"""
import json
import os
import socketserver
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler

sock, log_path = sys.argv[1], sys.argv[2]
lock = threading.Condition()
sessions = {"mine": []}   # name -> events


def log(line):
    with open(log_path, "a") as f:
        f.write(line + "\n")


def add(name, kind, data, partial=False):
    with lock:
        if name not in sessions:   # deleted while it answered
            return
        evs = sessions[name]
        seq = max([e["seq"] for e in evs if e["kind"] != "partial"], default=0)
        ev = {"seq": seq if partial else seq + 1, "kind": kind, "data": data}
        evs.append(ev)
        lock.notify_all()


def answer(name, text, msg_id):
    add(name, "message", {"text": text, "id": msg_id})
    time.sleep(0.2)
    add(name, "partial", {"text": "Let me "}, partial=True)
    add(name, "partial", {"text": "look that up."}, partial=True)
    add(name, "claude", {"type": "assistant", "message": {"content": [
        {"type": "text", "text": "Let me look that up."},
        {"type": "tool_use", "name": "WebSearch", "input": {"query": "logos"}}]}})
    time.sleep(0.2)
    final = '{"reply":"Done.","edits":[]}' if "JSON schema" in text else "Logos is a technology stack."
    if "JSON schema" not in text:
        add(name, "partial", {"text": "Logos is a technology stack."}, partial=True)
    add(name, "claude", {"type": "assistant", "message": {"content": [{"type": "text", "text": final}]}})
    if "SLOW" in text:
        time.sleep(3)
    add(name, "claude", {"type": "result", "subtype": "success", "is_error": False, "result": final})


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"

    def address_string(self):
        return "local"

    def log_message(self, *a):
        pass

    def reply(self, code, obj=None):
        body = b"" if obj is None else json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}")

    def do_GET(self):
        path, _, query = self.path.partition("?")
        if path == "/v1/peers":
            return self.reply(200, {"peers": [{"name": "atlas", "mesh": "office", "overlay": "fdb0::59", "online": True}],
                                    "self": [{"name": "laptop", "mesh": "office", "overlay": "fdb0::246"}]})
        if path == "/v1/sessions":
            with lock:
                out = [{"name": n, "last_seq": max([e["seq"] for e in evs if e["kind"] != "partial"], default=0)}
                       for n, evs in sessions.items()]
            return self.reply(200, {"sessions": out})
        parts = path.split("/")
        if len(parts) == 5 and parts[4] == "events" and parts[3] in sessions:
            after = int(dict(q.split("=") for q in query.split("&") if "=" in q).get("after", 0))
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            sent = 0
            deadline = time.time() + 20
            while time.time() < deadline:
                with lock:
                    evs = sessions.get(parts[3], [])
                    new = evs[sent:]
                    sent = len(evs)
                    if not new:
                        lock.wait(0.5)
                        continue
                for e in new:
                    if e["kind"] != "partial" and e["seq"] <= after:
                        continue
                    try:
                        self.wfile.write(("data: " + json.dumps(e) + "\n\n").encode())
                        self.wfile.flush()
                    except OSError:
                        return
            return
        return self.reply(404, {"error": "no such thing"})

    def do_POST(self):
        parts = self.path.split("/")
        if self.path == "/v1/sessions":
            b = self.body()
            log("create " + json.dumps(b, sort_keys=True))
            with lock:
                sessions[b["name"]] = []
            return self.reply(201, {"name": b["name"]})
        if len(parts) == 5 and parts[3] in sessions and parts[4] == "messages":
            b = self.body()
            log("message " + parts[3] + " " + json.dumps(b))
            threading.Thread(target=answer, args=(parts[3], b["text"], b.get("id", "")), daemon=True).start()
            return self.reply(202, {})
        if len(parts) == 5 and parts[3] in sessions and parts[4] == "interrupt":
            log("interrupt " + parts[3])
            return self.reply(202, {})
        return self.reply(404, {"error": "no such thing"})

    def do_DELETE(self):
        parts = self.path.split("/")
        if len(parts) == 4 and parts[3] in sessions:
            log("delete " + parts[3])
            with lock:
                del sessions[parts[3]]
            return self.reply(204)
        return self.reply(404, {"error": "no such session"})


class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


if os.path.exists(sock):
    os.unlink(sock)
Server(sock, Handler).serve_forever()
