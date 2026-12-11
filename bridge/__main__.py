import sys

from .acp import AcpClient
from .config import Config, ConfigError
from .server import create_server
from .sessions import SessionManager


def main():
    try:
        config = Config.from_env()
    except ConfigError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2
    acp = AcpClient(config.acp_command)
    acp.start()
    acp.initialize()
    sessions = SessionManager(
        acp, config.state_dir, config.cwd, ttl_seconds=config.session_ttl
    )
    server = create_server(config, sessions=sessions)
    print(f"listening on http://{config.bind}:{config.port}", file=sys.stderr)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
        acp.stop()
    return 0


if __name__ == "__main__":
    sys.exit(main())
