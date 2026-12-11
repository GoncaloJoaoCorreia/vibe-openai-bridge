import json
import os
import threading
import time
import uuid
from pathlib import Path

from .acp import AcpError


class SessionManager:
    def __init__(self, acp, state_dir, cwd, ttl_seconds=3600, clock=time.time):
        self.acp = acp
        self.state_path = Path(state_dir) / "sessions.json"
        self.cwd = cwd
        self.ttl_seconds = ttl_seconds
        self.clock = clock
        self._lock = threading.RLock()
        self._records = {}
        self._live = set()
        self._session_locks = {}
        self._load()

    def _load(self):
        if self.state_path.exists():
            self._records = json.loads(self.state_path.read_text(encoding="utf-8"))

    def _persist(self):
        self.state_path.parent.mkdir(parents=True, exist_ok=True)
        tmp = self.state_path.with_name(self.state_path.name + ".tmp")
        tmp.write_text(json.dumps(self._records, indent=2), encoding="utf-8")
        os.replace(tmp, self.state_path)

    @staticmethod
    def resolve_conversation_id(body):
        value = body.get("conversation_id") or body.get("user")
        return str(value) if value else str(uuid.uuid4())

    def session_lock(self, session_id):
        with self._lock:
            lock = self._session_locks.get(session_id)
            if lock is None:
                lock = threading.Lock()
                self._session_locks[session_id] = lock
            return lock

    def _close_and_forget(self, conversation_id):
        record = self._records.pop(conversation_id, None)
        if record is None:
            return
        session_id = record["session_id"]
        self._live.discard(session_id)
        try:
            self.acp.session_close(session_id)
        except AcpError:
            pass
        self._persist()

    def _evict_if_idle(self, conversation_id, now):
        record = self._records.get(conversation_id)
        if record is not None and now - record["last_used"] > self.ttl_seconds:
            self._close_and_forget(conversation_id)

    def acquire(self, conversation_id):
        now = self.clock()
        with self._lock:
            self._evict_if_idle(conversation_id, now)
            record = self._records.get(conversation_id)
            if record is None:
                session_id = self.acp.session_new(self.cwd)["sessionId"]
                self._records[conversation_id] = {
                    "session_id": session_id,
                    "last_used": now,
                }
                self._live.add(session_id)
                self._persist()
                return session_id
            session_id = record["session_id"]
            if session_id not in self._live:
                try:
                    self.acp.session_load(session_id, self.cwd)
                    self._live.add(session_id)
                except AcpError:
                    session_id = self.acp.session_new(self.cwd)["sessionId"]
                    self._records[conversation_id] = {
                        "session_id": session_id,
                        "last_used": now,
                    }
                    self._live.add(session_id)
                    self._persist()
                    return session_id
            record["last_used"] = now
            self._persist()
            return session_id

    def touch(self, conversation_id):
        with self._lock:
            record = self._records.get(conversation_id)
            if record is not None:
                record["last_used"] = self.clock()
                self._persist()

    def sweep(self):
        now = self.clock()
        with self._lock:
            for conversation_id in list(self._records):
                self._evict_if_idle(conversation_id, now)
