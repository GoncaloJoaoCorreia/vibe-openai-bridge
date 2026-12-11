import os
import sys
import tempfile
import unittest
from pathlib import Path

from bridge.acp import AcpClient, AcpError

FAKE = str(Path(__file__).parent / "fake_acp.py")


class AcpClientTestCase(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.log = os.path.join(self.tmp.name, "wire.log")
        self.state = os.path.join(self.tmp.name, "acp-state.json")
        env = dict(os.environ, FAKE_ACP_LOG=self.log, FAKE_ACP_STATE=self.state)
        self.acp = AcpClient([sys.executable, FAKE], env=env)

    def tearDown(self):
        self.acp.stop()
        self.tmp.cleanup()

    def wire(self):
        with open(self.log, "r", encoding="utf-8") as fh:
            return [line for line in fh if line.strip()]

    def test_initialize(self):
        result = self.acp.initialize()
        self.assertEqual(result["protocolVersion"], 1)
        self.assertEqual(result["agentInfo"]["name"], "fake-vibe")

    def test_prompt_collects_updates_and_returns_stop_reason(self):
        session_id = self.acp.session_new("/tmp")["sessionId"]
        updates = []
        result = self.acp.session_prompt(
            session_id, "hello", on_update=updates.append
        )
        self.assertEqual(result["stopReason"], "end_turn")
        self.assertEqual(result["usage"]["totalTokens"], 3)
        self.assertEqual(len(updates), 1)
        self.assertEqual(updates[0]["sessionUpdate"], "agent_message_chunk")
        self.assertEqual(updates[0]["content"]["text"], "echo:hello")

    def test_load_unknown_session_raises(self):
        with self.assertRaises(AcpError):
            self.acp.session_load("sess-doesnotexist", "/tmp")

    def test_load_known_session(self):
        session_id = self.acp.session_new("/tmp")["sessionId"]
        result = self.acp.session_load(session_id, "/tmp")
        self.assertEqual(result["sessionId"], session_id)
        self.acp.session_close(session_id)

    def test_unknown_method_raises(self):
        with self.assertRaises(AcpError):
            self.acp.request("bogus/method")


if __name__ == "__main__":
    unittest.main()
