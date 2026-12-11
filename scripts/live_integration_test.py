#!/usr/bin/env python3
"""Live integration test: runs the bridge against a real vibe-acp subprocess.

Requires MISTRAL_API_KEY in the environment and vibe-acp installed
(pip install "mistral-vibe==2.9.4" "mcp==1.30.0"). Exits non-zero on failure.
"""

import argparse
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


def request(base, token, method, path, body=None, timeout=180):
    req = urllib.request.Request(base + path, method=method)
    if token is not None:
        req.add_header("Authorization", "Bearer " + token)
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, data=data, timeout=timeout) as resp:
            return resp.status, resp.read().decode(), resp.headers.get("Content-Type")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode(), None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--binary", required=True, help="path to the built bridge binary")
    ap.add_argument("--port", type=int, default=18099)
    ap.add_argument("--token", required=True, help="bearer token the bridge should require")
    args = ap.parse_args()

    base = f"http://127.0.0.1:{args.port}"
    workdir = tempfile.mkdtemp(prefix="bridge-live-")
    state_file = os.path.join(workdir, "sessions.json")
    log = open(os.path.join(workdir, "bridge.log"), "ab")
    env = dict(
        os.environ,
        BRIDGE_AUTH_TOKEN=args.token,
        BRIDGE_PORT=str(args.port),
        BRIDGE_STATE_FILE=state_file,
        BRIDGE_SESSION_CWD=workdir,
    )

    failures = []

    def check(name, cond, detail=""):
        status = "PASS" if cond else "FAIL"
        print(f"[{status}] {name}" + (f" — {detail}" if detail and not cond else ""))
        if not cond:
            failures.append(name)

    def start_bridge():
        proc = subprocess.Popen([args.binary], env=env, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.time() + 30
        while time.time() < deadline:
            if proc.poll() is not None:
                raise RuntimeError("bridge exited during startup, see " + log.name)
            try:
                status, _, _ = request(base, args.token, "GET", "/healthz", timeout=5)
            except urllib.error.URLError:
                status = None
            if status == 200:
                return proc
            time.sleep(0.3)
        raise RuntimeError("bridge did not become healthy, see " + log.name)

    def stop_bridge(proc):
        proc.terminate()
        proc.wait(timeout=10)

    def chat(body):
        status, raw, _ = request(base, args.token, "POST", "/v1/chat/completions", body)
        return status, json.loads(raw) if status == 200 else raw

    proc = start_bridge()
    try:
        status, _, _ = request(base, None, "GET", "/healthz")
        check("healthz without token is 401", status == 401, f"got {status}")
        status, _, _ = request(base, "wrong-token", "GET", "/healthz")
        check("healthz with wrong token is 401", status == 401, f"got {status}")
        status, raw, _ = request(base, args.token, "GET", "/healthz")
        check("healthz with token is 200", status == 200, f"got {status}")

        status, raw, _ = request(base, args.token, "GET", "/v1/models")
        models = json.loads(raw)["data"] if status == 200 else []
        check("models lists vibe-acp", status == 200 and any(m["id"] == "vibe-acp" for m in models), raw[:200])

        status, body = chat({"model": "vibe-acp", "messages": [{"role": "user", "content": "Reply with exactly: PONG"}], "conversation_id": "live-1"})
        content = body["choices"][0]["message"]["content"] if status == 200 else ""
        check("turn 1 answers PONG", status == 200 and content.strip() == "PONG", f"{status} {content!r}")
        check("turn 1 has usage", status == 200 and isinstance(body.get("usage", {}).get("total_tokens"), int))

        status, body = chat({"model": "vibe-acp", "messages": [{"role": "user", "content": "What did I just ask you to reply with? Answer with that exact word."}], "conversation_id": "live-1"})
        content = body["choices"][0]["message"]["content"] if status == 200 else ""
        check("turn 2 same conversation remembers (PONG)", status == 200 and "PONG" in content, f"{status} {content!r}")

        status, raw, ct = request(base, args.token, "POST", "/v1/chat/completions", {"model": "vibe-acp", "messages": [{"role": "user", "content": "Say exactly: STREAM-OK"}], "conversation_id": "live-2", "stream": True})
        lines = [l for l in raw.splitlines() if l.startswith("data: ")] if status == 200 else []
        streamed = "".join(json.loads(l[6:])["choices"][0]["delta"].get("content", "") for l in lines if l[6:] != "[DONE]")
        check("stream content-type is text/event-stream", ct == "text/event-stream", f"got {ct}")
        check("stream ends with [DONE]", bool(lines) and lines[-1] == "data: [DONE]", raw[-100:])
        check("streamed content is STREAM-OK", "STREAM-OK" in streamed, repr(streamed))
    finally:
        stop_bridge(proc)

    proc = start_bridge()
    try:
        status, body = chat({"model": "vibe-acp", "messages": [{"role": "user", "content": "After this bridge restarted: what word did I ask you to reply with in this conversation? Answer with that exact word."}], "conversation_id": "live-1"})
        content = body["choices"][0]["message"]["content"] if status == 200 else ""
        check("after bridge restart, session resumes via session/load (PONG)", status == 200 and "PONG" in content, f"{status} {content!r}")
    finally:
        stop_bridge(proc)

    print()
    if failures:
        print(f"LIVE INTEGRATION: {len(failures)} FAILED: {', '.join(failures)} (log: {log.name})")
        return 1
    print(f"LIVE INTEGRATION: all checks passed (log: {log.name})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
