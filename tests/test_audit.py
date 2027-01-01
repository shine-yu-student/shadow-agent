"""Run the scanner on an isolated repository with synthetic secrets."""
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile

script = Path(__file__).resolve().parents[1] / "tools" / "audit_tracked.py"
with tempfile.TemporaryDirectory() as folder:
    os.chdir(folder)
    env = {k:v for k,v in os.environ.items() if not k.startswith("GIT_")}
    env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    def git(*args):
        subprocess.run(["git", "-c", "user.name=Test", "-c", "user.email=test@localhost", *args], check=True, env=env)
    secret = secrets.token_hex(32)
    def scan(rc, *args):
        p = subprocess.run([sys.executable, "-B", script, *args], text=True, capture_output=True, env=env)
        assert secret not in p.stdout + p.stderr, "scanner leaked test value"
        assert p.returncode == rc, (p.returncode, p.stdout, p.stderr)
        return p.stdout
    git("init","-q")
    p = Path("config.py")
    p.write_text("PROBE_KEY = '" + secret + "'\n")
    Path("session.bin").write_bytes(b"SA13" + secrets.token_bytes(36))
    git("add", ".")
    git("commit", "-qm", "test")
    git("rm", "-q", "session.bin")
    p.write_text("PROBE_KEY = os.environ['PROBE_KEY']\n")
    assert "secret-literal" in scan(1)
    git("add", ".")
    git("commit", "-qm", "clean")
    scan(0)
    p.write_text("https://name:" + secret + "@example.org\n")
    assert "url-credentials" in scan(1)
    git("restore", "config.py")
    findings = scan(1, "--history")
    assert all(label in findings for label in ("sensitive-path", "private-state-or-key", "secret-literal"))
    print("PASS credential preflight, history, unstaged changes and redacted output")
