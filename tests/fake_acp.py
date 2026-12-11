import json
import os
import sys
import uuid

LOG = os.environ.get("FAKE_ACP_LOG")
STATE = os.environ.get("FAKE_ACP_STATE")


def log(direction, msg):
    if LOG:
        with open(LOG, "a", encoding="utf-8") as fh:
            fh.write(json.dumps({"dir": direction, "msg": msg}) + "\n")


def load_state():
    if STATE and os.path.exists(STATE):
        with open(STATE, "r", encoding="utf-8") as fh:
            return json.load(fh)
    return {}


def save_state(state):
    if STATE:
        with open(STATE, "w", encoding="utf-8") as fh:
            json.dump(state, fh)


def send(payload):
    sys.stdout.write(json.dumps(payload) + "\n")
    sys.stdout.flush()
    log("out", payload)


def main():
    state = load_state()
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        msg = json.loads(line)
        log("in", msg)
        if "method" not in msg:
            continue
        method = msg["method"]
        params = msg.get("params", {})
        if method == "initialize":
            result = {
                "protocolVersion": 1,
                "agentInfo": {"name": "fake-vibe", "version": "0.0.0"},
                "authMethods": [],
            }
        elif method == "session/new":
            session_id = "sess-" + uuid.uuid4().hex[:8]
            state[session_id] = {"cwd": params.get("cwd")}
            save_state(state)
            result = {
                "sessionId": session_id,
                "configOptions": [],
                "models": {},
                "modes": [],
            }
        elif method == "session/load":
            state = load_state()
            session_id = params.get("sessionId")
            if session_id in state:
                result = {"sessionId": session_id, "configOptions": []}
            else:
                send(
                    {
                        "jsonrpc": "2.0",
                        "id": msg["id"],
                        "error": {"code": -32602, "message": "unknown session"},
                    }
                )
                continue
        elif method == "session/close":
            state.pop(params.get("sessionId"), None)
            save_state(state)
            result = {}
        elif method == "session/cancel":
            result = {}
        elif method == "session/set_config_option":
            result = {}
        elif method == "session/prompt":
            session_id = params.get("sessionId")
            text = params["prompt"][0]["text"]
            send(
                {
                    "jsonrpc": "2.0",
                    "method": "session/update",
                    "params": {
                        "sessionId": session_id,
                        "sessionUpdate": {
                            "sessionUpdate": "agent_message_chunk",
                            "content": {"type": "text", "text": f"echo:{text}"},
                        },
                    },
                }
            )
            result = {
                "stopReason": "end_turn",
                "usage": {"inputTokens": 1, "outputTokens": 2, "totalTokens": 3},
                "userMessageId": "user-1",
            }
        else:
            send(
                {
                    "jsonrpc": "2.0",
                    "id": msg["id"],
                    "error": {"code": -32601, "message": f"unknown method {method}"},
                }
            )
            continue
        send({"jsonrpc": "2.0", "id": msg["id"], "result": result})


if __name__ == "__main__":
    main()
