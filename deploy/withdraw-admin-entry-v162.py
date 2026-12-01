"""Route admin SPA entry pages to the same release as its withdrawal list API."""
import re
import subprocess
import sys
from pathlib import Path


def main():
    primary = sys.argv[1] == "main"
    edge = Path("/root/fanapi-return-20261113/Caddyfile" if primary else "/etc/caddy/Caddyfile")
    binary = str(edge.parent / "caddy") if primary else "caddy"
    before = edge.read_bytes()
    after, count = re.subn(
        rb"(?m)^([ \t]*@lotteryGift\d+ path [^\n]* /admin/withdrawals) / ",
        rb"\1 /admin /admin/* / ",
        before,
    )
    if count != (2 if primary else 1):
        raise RuntimeError("Live proxy rules differ from the expected release")
    backup = edge.with_name("Caddyfile.before-withdraw-admin-v162")
    with backup.open("xb") as stream:
        stream.write(before)
    candidate = edge.with_name("Caddyfile.withdraw-admin-v162")
    candidate.write_bytes(after)
    subprocess.run([binary, "adapt", "--adapter", "caddyfile", "--config", str(candidate)], check=True, stdout=subprocess.DEVNULL)
    if edge.read_bytes() != before:
        raise RuntimeError("Live configuration changed during validation")
    reload_command = ([binary, "reload", "--config", str(edge), "--address", "127.0.0.1:12019"]
                      if primary else ["systemctl", "reload", "caddy"])
    edge.write_bytes(after)
    try:
        subprocess.run(reload_command, check=True)
    except subprocess.CalledProcessError:
        edge.write_bytes(before)
        subprocess.run(reload_command, check=True)
        raise


if __name__ == "__main__":
    main()
