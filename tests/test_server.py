import http.client
import json
import os
import tempfile
import threading
import unittest

from bridge.config import Config, ConfigError
from bridge.server import create_server

TOKEN = "test-token-123"


def make_config(**overrides):
    env = {
        "VIBE_BRIDGE_BIND": "127.0.0.1",
        "VIBE_BRIDGE_PORT": "0",
        "VIBE_BRIDGE_TOKEN": TOKEN,
    }
    env.update(overrides)
    return Config.from_env(env)


class ServerTestCase(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.config = make_config()
        cls.server = create_server(cls.config)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.port = cls.server.server_address[1]

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()
        cls.thread.join(timeout=5)

    def request(self, method, path, token=TOKEN):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        headers = {}
        if token is not None:
            headers["Authorization"] = f"Bearer {token}"
        conn.request(method, path, headers=headers)
        resp = conn.getresponse()
        body = resp.read()
        conn.close()
        return resp.status, json.loads(body)

    def test_healthz_with_token(self):
        status, body = self.request("GET", "/healthz")
        self.assertEqual(status, 200)
        self.assertEqual(body, {"status": "ok"})

    def test_missing_token_gets_401(self):
        status, body = self.request("GET", "/healthz", token=None)
        self.assertEqual(status, 401)
        self.assertEqual(body["error"]["type"], "authentication_error")

    def test_wrong_token_gets_401(self):
        status, _ = self.request("GET", "/healthz", token="wrong")
        self.assertEqual(status, 401)

    def test_malformed_auth_header_gets_401(self):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        conn.request("GET", "/healthz", headers={"Authorization": TOKEN})
        resp = conn.getresponse()
        resp.read()
        conn.close()
        self.assertEqual(resp.status, 401)

    def test_unknown_route_gets_404_when_authed(self):
        status, body = self.request("GET", "/nope")
        self.assertEqual(status, 404)
        self.assertEqual(body["error"]["type"], "not_found")

    def test_unknown_route_gets_401_when_unauthed(self):
        status, _ = self.request("GET", "/nope", token=None)
        self.assertEqual(status, 401)


class ConfigTestCase(unittest.TestCase):
    def test_non_loopback_bind_refused(self):
        for bind in ("0.0.0.0", "192.168.1.10", "::", "8.8.8.8"):
            with self.subTest(bind=bind):
                with self.assertRaises(ConfigError):
                    make_config(VIBE_BRIDGE_BIND=bind)

    def test_loopback_binds_accepted(self):
        for bind in ("127.0.0.1", "127.0.0.2", "::1"):
            with self.subTest(bind=bind):
                config = make_config(VIBE_BRIDGE_BIND=bind)
                self.assertEqual(config.bind, bind)

    def test_hostname_bind_refused(self):
        with self.assertRaises(ConfigError):
            make_config(VIBE_BRIDGE_BIND="localhost")

    def test_missing_token_refused(self):
        with self.assertRaises(ConfigError):
            Config.from_env({"VIBE_BRIDGE_PORT": "0"})

    def test_token_from_file(self):
        with tempfile.NamedTemporaryFile(
            "w", suffix=".token", delete=False
        ) as fh:
            fh.write(f"{TOKEN}\n")
            path = fh.name
        try:
            env = {"VIBE_BRIDGE_PORT": "0", "VIBE_BRIDGE_TOKEN_FILE": path}
            config = Config.from_env(env)
            self.assertTrue(config.check_token(TOKEN))
        finally:
            os.unlink(path)

    def test_invalid_port_refused(self):
        with self.assertRaises(ConfigError):
            make_config(VIBE_BRIDGE_PORT="not-a-port")
        with self.assertRaises(ConfigError):
            make_config(VIBE_BRIDGE_PORT="70000")


if __name__ == "__main__":
    unittest.main()
