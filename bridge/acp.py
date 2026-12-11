import json
import subprocess
import threading


class AcpError(Exception):
    pass


class AcpClient:
    def __init__(self, command, env=None, permission_handler=None, request_timeout=120):
        self.command = list(command)
        self.env = env
        self.permission_handler = permission_handler
        self.request_timeout = request_timeout
        self._proc = None
        self._write_lock = threading.Lock()
        self._next_id = 0
        self._pending = {}
        self._update_handlers = {}

    def start(self):
        if self._proc is not None:
            return
        self._proc = subprocess.Popen(
            self.command,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            text=True,
            bufsize=1,
            env=self.env,
        )
        self._reader = threading.Thread(target=self._read_loop, daemon=True)
        self._reader.start()

    def stop(self):
        proc = self._proc
        self._proc = None
        if proc is None:
            return
        for stream in (proc.stdin, proc.stdout):
            try:
                stream.close()
            except Exception:
                pass
        try:
            proc.terminate()
            proc.wait(timeout=5)
        except Exception:
            proc.kill()

    def _read_loop(self):
        for line in self._proc.stdout:
            line = line.strip()
            if not line:
                continue
            try:
                msg = json.loads(line)
            except json.JSONDecodeError:
                continue
            self._handle_message(msg)

    def _handle_message(self, msg):
        if "method" not in msg and "id" in msg:
            entry = self._pending.pop(msg["id"], None)
            if entry is not None:
                entry["msg"] = msg
                entry["event"].set()
            return
        method = msg.get("method")
        if method == "session/request_permission":
            handler = self.permission_handler
            outcome = handler(msg) if handler else {"outcome": "cancelled"}
            self._send({"jsonrpc": "2.0", "id": msg["id"], "result": {"outcome": outcome}})
            return
        if method == "session/update":
            session_id = msg.get("params", {}).get("sessionId")
            handler = self._update_handlers.get(session_id)
            if handler is not None:
                handler(msg.get("params", {}).get("sessionUpdate", {}))
            return

    def _send(self, payload):
        with self._write_lock:
            self._proc.stdin.write(json.dumps(payload) + "\n")
            self._proc.stdin.flush()

    def request(self, method, params=None):
        self.start()
        with self._write_lock:
            self._next_id += 1
            req_id = self._next_id
        entry = {"event": threading.Event(), "msg": None}
        self._pending[req_id] = entry
        self._send({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}})
        if not entry["event"].wait(self.request_timeout):
            self._pending.pop(req_id, None)
            raise AcpError(f"timeout waiting for response to {method}")
        msg = entry["msg"]
        if "error" in msg:
            raise AcpError(f"{method} failed: {msg['error']}")
        return msg.get("result", {})

    def initialize(self):
        return self.request(
            "initialize",
            {
                "protocolVersion": 1,
                "clientInfo": {"name": "vibe-openai-bridge", "version": "0.1.0"},
                "clientCapabilities": {
                    "fs": {"readTextFile": False, "writeTextFile": False}
                },
            },
        )

    def session_new(self, cwd):
        return self.request("session/new", {"cwd": cwd, "mcpServers": []})

    def session_load(self, session_id, cwd):
        return self.request(
            "session/load", {"sessionId": session_id, "cwd": cwd, "mcpServers": []}
        )

    def session_close(self, session_id):
        return self.request("session/close", {"sessionId": session_id})

    def session_set_config_option(self, session_id, key, value):
        return self.request(
            "session/set_config_option",
            {"sessionId": session_id, "configOption": {"key": key, "value": value}},
        )

    def session_cancel(self, session_id):
        return self.request("session/cancel", {"sessionId": session_id})

    def session_prompt(self, session_id, text, on_update=None):
        if on_update is not None:
            self._update_handlers[session_id] = on_update
        try:
            return self.request(
                "session/prompt",
                {
                    "sessionId": session_id,
                    "prompt": [{"type": "text", "text": text}],
                },
            )
        finally:
            if on_update is not None:
                self._update_handlers.pop(session_id, None)
