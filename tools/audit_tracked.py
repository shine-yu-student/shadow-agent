"""Offline preflight for Shadow Agent. Only report paths, line numbers and rule names."""
import argparse
import os
from pathlib import Path
import re
import subprocess
import sys

SENSITIVE = {
    ".npmrc", ".netrc", ".envrc", "id_rsa", "id_ed25519", "id_ecdsa",
    "credentials.json", "credentials", "service-account.json", "session.bin",
    "probe.key", "work.key", "settings.local.json", "auth.json", ".git-credentials",
}
RULES = {
    "private-key": rb"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY(?: BLOCK)?-----",
    "pair-code": rb"SA1-[A-Za-z0-9_-]{54}(?![A-Za-z0-9_-])",
    "secret-literal": rb"""(?i)\b(?:probe_key|blob_read_write_token|vercel_token|api[_-]?key|password|auth[_-]?token|access[_-]?token|client[_-]?secret|private[_-]?key)\b['"]?\s*(?::=?|=)\s*(?!process\.env\.[a-z0-9_]+\b)['"]?[a-z0-9_+./=-]{12,}(?=['"\s,;}\]]|$)""",
    "provider-token": rb"\b(?:github_pat_[\w]{30,}|gh[pousr]_[\w]{30,}|(?:AKIA|ASIA)[A-Z0-9]{16}|xox[baprs]-[\w-]{20,}|sk-(?:proj-)?[\w-]{28,}|vercel_blob_rw_[\w-]{20,}|vcp_[\w-]{24,})",
    "authorization": rb"""(?i)\b(?:bearer|basic)\s+[a-z0-9_./+=-]{24,}""",
    "url-credentials": rb"""(?i)\b(?:https?|socks5|postgres(?:ql)?|mysql|redis)://[^\s/"'@]+:[^\s/"'@]+@""",
    "raw-secret": rb"(?im)^\s*[0-9a-f]{64}\s*$",
}
RULES = [(name, re.compile(pattern)) for name, pattern in RULES.items()]


def git(*args):
    return subprocess.check_output(["git", *args])


def sensitive(path):
    parts = path.lower().split("/")
    name = parts[-1]
    return (name in SENSITIVE or name.endswith((".key", ".pem", ".p12", ".pfx", ".private"))
            or (name == ".env" or name.startswith(".env.") and name != ".env.example")
            or any(s in (".vercel", ".ssh", "io.shadowagent.shadow") or
                   s.startswith(("shadow-pair-", "shadow-backup-")) for s in parts[:-1]))


def inspect(path, blob):
    if blob.startswith((b"SA12", b"SA13")) or (len(blob) == 32 and not blob.isascii()):
        yield 1, "private-state-or-key"
    for label, rule in RULES:
        for match in rule.finditer(blob):
            # The proxy validation fixture uses a deliberately invalid two-letter example.
            if (path == "desktop/hub_test.go" and label == "url-credentials"
                    and match.group().endswith(b"//user:pw@") and blob[match.end():].startswith(b'a:42"')):
                continue
            yield blob.count(b"\n", 0, match.start()) + 1, label


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--history", action="store_true", help="also check commits reachable from local refs")
    args = parser.parse_args()
    os.chdir(os.fsdecode(git("rev-parse", "--show-toplevel").rstrip(b"\n")))
    findings = set()
    seen = set()
    index = {}

    def check(where, path, blob):
        if sensitive(path):
            findings.add((where, path, 0, "sensitive-path"))
        for line, rule in inspect(path, blob):
            findings.add((where, path, line, rule))

    def records(where, rows, cat):
        for row in rows.rstrip(b"\0").split(b"\0"):
            if not row:
                continue
            meta, raw = row.split(b"\t", 1)
            path = os.fsdecode(raw)
            mode, second, third = meta.split()
            if where == "index":
                if third != b"0":
                    raise SystemExit("Resolve index conflicts before scanning")
                oid = index[path] = second
            else:
                oid = third
            if mode == b"160000":
                raise SystemExit("Submodule requires a separate audit")
            if (path, oid) in seen:
                continue
            seen.add((path, oid))
            cat.stdin.write(oid + b"\n")
            cat.stdin.flush()
            header = cat.stdout.readline().split()
            if len(header) != 3 or header[:2] != [oid, b"blob"]:
                raise SystemExit("Failed to read Git blob")
            data = cat.stdout.read(int(header[2]))
            if cat.stdout.read(1) != b"\n":
                raise SystemExit("Incomplete Git blob")
            check(where, path, data)

    commits = git("rev-list", "--all").splitlines() if args.history else []
    with subprocess.Popen(["git","cat-file","--batch"], stdin=subprocess.PIPE, stdout=subprocess.PIPE) as cat:
        records("index", git("ls-files", "--stage", "-z"), cat)
        for commit in commits:
            records(commit[:10].decode(), git("ls-tree", "-r", "-z", commit), cat)
        cat.stdin.close()
        if cat.wait():
            raise SystemExit("Failed to read repository")
    changed = 0
    for raw in git("diff-files", "--name-only", "-z").split(b"\0"):
        path = os.fsdecode(raw)
        if path not in index:
            continue
        file = Path(path)
        if any(p.is_symlink() for p in file.parents):
            raise SystemExit("Refusing to follow a changed directory symlink")
        if file.is_symlink():
            check("worktree", path, os.fsencode(os.readlink(file)))
        elif file.is_file():
            check("worktree", path, file.read_bytes())
        else:
            continue
        changed += 1
    for where, path, line, rule in sorted(findings):
        print(f"{where} {ascii(path)} line {line} [{rule}]")
    print(f"Tracked {len(index)}, unstaged {changed}, commits {len(commits)}, unique file versions {len(seen)}, findings {len(findings)}")
    return int(bool(findings))


if __name__ == "__main__":
    sys.exit(main())
