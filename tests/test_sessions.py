import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

from bridge.acp import AcpClient
from bridge.sessions import SessionManager

FAKE = str(Path(__file__).parent / "fake_acp.py")


class FakeClock:
    def __init__(self, now=1000.0):
        self.now = now

    def __call__(self):
        return self.now

    def advance(self, seconds):
        self.now += seconds


class SessionManagerTestCase(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.log = os.path.join(self.tmp.name, "wire.log")
        self.state = os.path.join(self.tmp.name, "acp-state.json")
        self.state_dir = os.path.join(self.tmp.name, "bridge-state")
        env = dict(os.environ, FAKE_ACP_LOG=self.log, FAKE_ACP_STATE=self.state)
        self.acp = AcpClient([sys.executable, FAKE], env=env)
        self.clock = FakeClock()
        self.manager = SessionManager(
            self.acp, self.state_dir, "/tmp", ttl_seconds=60, clock=self.clock
        )

    def tearDown(self):
        self.acp.stop()
        self.tmp.cleanup()

    def wire_methods(self):
        methods = []
        with open(self.log, "r", encoding="utf-8") as fh:
            for line in fh:
                entry = json.loads(line)
                if entry["dir"] == "in" and "method" in entry["msg"]:
                    methods.append(entry["msg"]["method"])
        return methods

    def persisted(self):
        path = Path(self.state_dir) / "sessions.json"
        return json.loads(path.read_text(encoding="utf-8"))

    def test_resolve_conversation_id_order(self):
        self.assertEqual(
            SessionManager.resolve_conversation_id(
                {"conversation_id": "c1", "user": "u1"}
            ),
            "c1",
        )
        self.assertEqual(SessionManager.resolve_conversation_id({"user": "u1"}), "u1")
        fresh = SessionManager.resolve_conversation_id({})
        self.assertNotEqual(fresh, SessionManager.resolve_conversation_id({}))

    def test_first_use_creates_session_and_persists(self):
        session_id = self.manager.acquire("conv-1")
        self.assertTrue(session_id.startswith("sess-"))
        self.assertIn("session/new", self.wire_methods())
        self.assertEqual(self.persisted()["conv-1"]["session_id"], session_id)

    def test_same_conversation_reuses_session(self):
        first = self.manager.acquire("conv-1")
        second = self.manager.acquire("conv-1")
        self.assertEqual(first, second)
        self.assertEqual(self.wire_methods().count("session/new"), 1)
        self.assertNotIn("session/load", self.wire_methods())

    def test_restart_resumes_via_session_load(self):
        session_id = self.manager.acquire("conv-1")
        restarted = SessionManager(
            self.acp, self.state_dir, "/tmp", ttl_seconds=60, clock=self.clock
        )
        again = restarted.acquire("conv-1")
        self.assertEqual(again, session_id)
        self.assertIn("session/load", self.wire_methods())

    def test_stale_session_falls_back_to_new(self):
        session_id = self.manager.acquire("conv-1")
        os.unlink(self.state)
        restarted = SessionManager(
            self.acp, self.state_dir, "/tmp", ttl_seconds=60, clock=self.clock
        )
        fresh = restarted.acquire("conv-1")
        self.assertNotEqual(fresh, session_id)
        methods = self.wire_methods()
        self.assertIn("session/load", methods)
        self.assertEqual(methods.count("session/new"), 2)
        self.assertEqual(self.persisted()["conv-1"]["session_id"], fresh)

    def test_idle_ttl_eviction_closes_session(self):
        session_id = self.manager.acquire("conv-1")
        self.clock.advance(120)
        self.manager.sweep()
        self.assertIn("session/close", self.wire_methods())
        self.assertNotIn("conv-1", self.persisted())
        fresh = self.manager.acquire("conv-1")
        self.assertNotEqual(fresh, session_id)

    def test_active_session_not_evicted(self):
        session_id = self.manager.acquire("conv-1")
        self.clock.advance(30)
        self.manager.sweep()
        self.assertEqual(self.manager.acquire("conv-1"), session_id)
        self.assertNotIn("session/close", self.wire_methods())


if __name__ == "__main__":
    unittest.main()
