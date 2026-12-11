import hmac
import ipaddress
import os
from dataclasses import dataclass


class ConfigError(Exception):
    pass


@dataclass(frozen=True)
class Config:
    bind: str
    port: int
    token: str

    @staticmethod
    def from_env(env=None):
        env = os.environ if env is None else env
        bind = env.get("VIBE_BRIDGE_BIND", "127.0.0.1")
        try:
            ip = ipaddress.ip_address(bind)
        except ValueError:
            raise ConfigError(f"invalid bind address: {bind!r}")
        if not ip.is_loopback:
            raise ConfigError(
                f"refusing non-loopback bind {bind!r}: the bridge must never be "
                "reachable beyond the host"
            )
        port_raw = env.get("VIBE_BRIDGE_PORT", "8787")
        try:
            port = int(port_raw)
        except ValueError:
            raise ConfigError(f"invalid port: {port_raw!r}")
        if not 0 <= port < 65536:
            raise ConfigError(f"port out of range: {port}")
        token = env.get("VIBE_BRIDGE_TOKEN")
        if not token:
            token_file = env.get("VIBE_BRIDGE_TOKEN_FILE")
            if token_file:
                with open(token_file, "r", encoding="utf-8") as fh:
                    token = fh.read().strip()
        if not token:
            raise ConfigError(
                "no bearer token configured: set VIBE_BRIDGE_TOKEN or "
                "VIBE_BRIDGE_TOKEN_FILE"
            )
        return Config(bind=str(ip), port=port, token=token)

    def check_token(self, presented):
        return hmac.compare_digest(presented or "", self.token)
