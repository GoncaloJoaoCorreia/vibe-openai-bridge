import hmac
import ipaddress
import os
import shlex
from dataclasses import dataclass, field


class ConfigError(Exception):
    pass


@dataclass(frozen=True)
class Config:
    bind: str
    port: int
    token: str
    state_dir: str
    acp_command: list = field(default_factory=lambda: ["vibe-acp"])
    cwd: str = ""
    session_ttl: int = 3600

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
        state_dir = env.get(
            "VIBE_BRIDGE_STATE_DIR",
            os.path.join(os.path.expanduser("~"), ".vibe-openai-bridge"),
        )
        acp_command = shlex.split(env.get("VIBE_BRIDGE_ACP_COMMAND", "vibe-acp"))
        cwd = env.get("VIBE_BRIDGE_CWD", os.getcwd())
        ttl_raw = env.get("VIBE_BRIDGE_SESSION_TTL_SECONDS", "3600")
        try:
            session_ttl = int(ttl_raw)
        except ValueError:
            raise ConfigError(f"invalid session TTL: {ttl_raw!r}")
        if session_ttl < 0:
            raise ConfigError(f"session TTL must be >= 0: {session_ttl}")
        return Config(
            bind=str(ip),
            port=port,
            token=token,
            state_dir=state_dir,
            acp_command=acp_command,
            cwd=cwd,
            session_ttl=session_ttl,
        )

    def check_token(self, presented):
        return hmac.compare_digest(presented or "", self.token)
