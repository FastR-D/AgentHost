"""
AgentHost deployment script.

Usage:
    fab deploy          build locally then deploy to server
    fab deploy --skip-build   deploy without rebuilding
    fab stop            stop the server
    fab logs            tail the remote log
    fab status          show running status
    fab token           print current access token and URL
    fab node-token      print the node join token

Requirements:
    pip install fabric

Configuration in deploy/.fab.env:
    AGENTHOST_HOST          SSH alias or user@host from local configuration
    AGENTHOST_DIR           remote install directory (default /work/agenthost-linux-amd64)
    AGENTHOST_SSH_KEY       path to SSH private key (e.g. ~/.ssh/id_ed25519)
    AGENTHOST_SSH_PASSWORD  or use password auth
"""

import os
import subprocess
import sys
import time
from pathlib import Path

from fabric import Connection, task

# ── config ────────────────────────────────────────────────────────────────────

def _load_env():
    env_file = Path(__file__).parent / ".fab.env"
    if env_file.exists():
        for line in env_file.read_text().splitlines():
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                k, v = line.split("=", 1)
                os.environ.setdefault(k.strip(), v.strip())

_load_env()

DEFAULT_HOST    = os.environ.get("AGENTHOST_HOST", "")
REMOTE_DIR      = os.environ.get("AGENTHOST_DIR",  "/work/agenthost-linux-amd64")
DEPLOY_KEY      = os.environ.get("AGENTHOST_SSH_KEY", "")
DEPLOY_PASSWORD = os.environ.get("AGENTHOST_SSH_PASSWORD", "")
REPO_ROOT       = Path(__file__).parent.parent  # project root


def _conn(host=None):
    host = host or DEFAULT_HOST
    if not host:
        raise SystemExit("Set AGENTHOST_HOST in deploy/.fab.env or pass --host.")
    kwargs = {}
    if DEPLOY_KEY:
        kwargs["connect_kwargs"] = {"key_filename": os.path.expanduser(DEPLOY_KEY)}
    elif DEPLOY_PASSWORD:
        kwargs["connect_kwargs"] = {"password": DEPLOY_PASSWORD}
    return Connection(host, **kwargs)


def _build():
    """Build linux/amd64 binary locally via Docker."""
    print("==> building linux/amd64 binary locally...")
    result = subprocess.run(
        ["bash", "build.sh"],
        cwd=str(REPO_ROOT),
    )
    if result.returncode != 0:
        print("build failed", file=sys.stderr)
        sys.exit(1)
    print("==> build done")


def _require_standalone(c):
    if c.run("test -L /home/dev/ci-releases/agenthost/current", hide=True, warn=True).ok:
        raise SystemExit("AgentHost on this host is managed by FastDeploy. Use the GitHub deployment workflow.")


# ── tasks ─────────────────────────────────────────────────────────────────────

@task(default=True)
def deploy(c, host=None, skip_build=False):
    """Build locally then upload binary and restart the server."""
    c = _conn(host)
    _require_standalone(c)
    if not skip_build:
        _build()

    print(f"==> deploying to {host or DEFAULT_HOST}  dir={REMOTE_DIR}")

    # ensure dir exists
    c.run(f"mkdir -p {REMOTE_DIR}/bin", hide=True)

    # upload next to the running binary (overwriting it in place fails: text file busy)
    c.put(str(REPO_ROOT / "bin" / "agenthost-linux-amd64"), f"{REMOTE_DIR}/bin/agenthost.new")
    c.run(f"chmod +x {REMOTE_DIR}/bin/agenthost.new", hide=True)

    # upload start.sh (picks up any changes)
    c.put(str(REPO_ROOT / "start.sh"), f"{REMOTE_DIR}/start.sh")
    c.run(f"chmod +x {REMOTE_DIR}/start.sh", hide=True)

    # copy .env.example if no .env exists yet
    c.run(
        f"[ -f {REMOTE_DIR}/.env ] || "
        f"cp {REMOTE_DIR}/.env.example {REMOTE_DIR}/.env 2>/dev/null || true",
        hide=True, warn=True,
    )

    # stop old process
    # (it may have been started as ./bin/agenthost, so match the process name, not the path)
    c.run(
        f"cd {REMOTE_DIR}; kill $(cat agenthost.pid 2>/dev/null) 2>/dev/null; pkill -x agenthost; "
        f"for i in $(seq 20); do pgrep -x agenthost >/dev/null || break; sleep 0.5; done; "
        f"mv -f bin/agenthost.new bin/agenthost",
        hide=True, warn=True,
    )

    # start detached (setsid so it survives SSH session close); .env holds
    # AGENTHOST_ADDR / AGENTHOST_LOCAL_NODE etc. — the binary does not read it itself
    c.run(
        f"cd {REMOTE_DIR} && "
        f"set -a && {{ [ ! -f .env ] || . ./.env; }} && set +a && "
        f"(setsid {REMOTE_DIR}/bin/agenthost >> agenthost.log 2>&1 </dev/null & echo $! > agenthost.pid) && "
        f"sleep 2 && echo pid=$(cat agenthost.pid)",
        echo=True,
    )

    time.sleep(3)
    c.run(f"tail -8 {REMOTE_DIR}/agenthost.log", echo=True)
    r = c.run("curl -fsS http://127.0.0.1:8080/healthz && echo ' healthz OK'", warn=True)
    if "OK" not in (r.stdout + r.stderr):
        print("WARNING: healthz failed — check logs with: fab logs")
    else:
        token(c, host=host or DEFAULT_HOST)


@task
def stop(c, host=None):
    """Stop the running AgentHost process."""
    c = _conn(host)
    _require_standalone(c)
    c.run("pkill -x agenthost || true", warn=True)
    c.run(f"rm -f {REMOTE_DIR}/agenthost.pid", hide=True, warn=True)
    print("stopped")


@task
def logs(c, host=None):
    """Tail the remote log."""
    c = _conn(host)
    c.run(f"tail -f {REMOTE_DIR}/agenthost.log", pty=True)


@task
def status(c, host=None):
    """Show running status and last log lines."""
    c = _conn(host)
    pid_running = c.run(
        f"kill -0 $(cat {REMOTE_DIR}/agenthost.pid 2>/dev/null) 2>/dev/null && echo running || echo stopped",
        hide=True, warn=True,
    ).stdout.strip()
    print(f"process: {pid_running}")
    c.run(f"tail -10 {REMOTE_DIR}/agenthost.log", warn=True)


@task
def token(c, host=None):
    """Print the current access token and open URL."""
    c = _conn(host)
    tok = c.run(
        f"cat {REMOTE_DIR}/data/token 2>/dev/null || "
        f"grep 'Token:' {REMOTE_DIR}/agenthost.log 2>/dev/null | tail -1",
        hide=True, warn=True,
    ).stdout.strip().replace("Token:", "").strip()
    host_part = (host or DEFAULT_HOST).split("@")[-1]
    print(f"\n  Token: {tok}")
    print(f"  Open:  http://{host_part}/?token={tok}\n")


@task
def node_token(c, host=None):
    """Print the node join token (for connecting remote nodes)."""
    c = _conn(host)
    tok = c.run(f"cat {REMOTE_DIR}/data/node-token 2>/dev/null", hide=True, warn=True).stdout.strip()
    host_part = (host or DEFAULT_HOST).split("@")[-1]
    print(f"\n  Node token: {tok}")
    print(f"\n  Connect with:")
    print(f"  ./start.sh node --hub http://{host_part} --token {tok} --name my-machine\n")
