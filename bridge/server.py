import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def error_body(message, err_type, code):
    return {"error": {"message": message, "type": err_type, "code": code}}


class BridgeServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, config, routes, sessions=None):
        self.config = config
        self.routes = routes
        self.sessions = sessions
        super().__init__((config.bind, config.port), BridgeHandler)


class BridgeHandler(BaseHTTPRequestHandler):
    server_version = "vibe-openai-bridge/0.1"
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        pass

    def send_json(self, status, payload):
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def authorized(self):
        header = self.headers.get("Authorization", "")
        scheme, _, presented = header.partition(" ")
        if scheme.lower() != "bearer" or not self.server.config.check_token(presented):
            self.send_json(
                401,
                error_body(
                    "missing or invalid bearer token", "authentication_error", 401
                ),
            )
            return False
        return True

    def dispatch(self, method):
        if not self.authorized():
            return
        handler = self.server.routes.get((method, self.path))
        if handler is None:
            self.send_json(
                404,
                error_body(f"no route for {method} {self.path}", "not_found", 404),
            )
            return
        handler(self)

    def do_GET(self):
        self.dispatch("GET")

    def do_POST(self):
        self.dispatch("POST")


def healthz(handler):
    handler.send_json(200, {"status": "ok"})


def default_routes():
    return {("GET", "/healthz"): healthz}


def create_server(config, routes=None, sessions=None):
    return BridgeServer(
        config, routes if routes is not None else default_routes(), sessions
    )
