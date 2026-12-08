#!/usr/bin/env python3
"""Builds and runs VyOS lab VMs with QEMU/KVM.

build  installs a VyOS ISO to a disk image over the serial console and
       configures it for lab use (SSH, HTTP API with GraphQL, LLDP on eth1,
       commit-confirm reload).
run    starts a VM on a copy-on-write overlay of that image. VMs started
       with the same --segment see each other on eth1.

Needs qemu-system-x86_64, qemu-img and access to /dev/kvm; standard library
only.
"""

import argparse
import os
import re
import secrets
import select
import subprocess
import sys
import time

LOGIN = "vyos"
# Password of the live ISO, kept for the installed image.
PASSWORD = "vyos"

SHELL_PROMPT = r"vyos@\S+:~\$ $"
CONFIG_PROMPT = r"vyos@\S+# $"

ANSI = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]|\x1b[()][A-Z0-9]|\x1b[=>]|\r")

# The questions of "install image" and their answers, tried in order.
INSTALL_ANSWERS = [
    (r"Would you like to continue\? \[y/N\] $", "y"),
    (r"name this image\?.*\) $", ""),
    (r"enter a password for the \S+ user.*: $", PASSWORD),
    (r"confirm password.*: $", PASSWORD),
    (r"console should be used by default\?.*\) $", "S"),
    (r"should be used for installation\?.*\) $", ""),
    (r"Continue\? \[y/N\] $", "y"),
    (r"use all the free space on the drive\? \[Y/n\] $", ""),
    (r"as boot config\?.*\) $", ""),
]

CONFIG_ERRORS = re.compile(r"Set failed|Commit failed|is not valid|Configuration path: .* is not valid")


def lab_config(api_key):
    return [
        "set interfaces ethernet eth0 address dhcp",
        "set service ssh",
        f"set service https api keys id lab key '{api_key}'",
        "set service https api rest",
        "set service https api graphql",
        "set service lldp interface eth1",
        "set system config-management commit-confirm action reload",
    ]


class ConsoleError(Exception):
    pass


class Console:
    """A VM whose serial console is this process's pipe to QEMU."""

    def __init__(self, qemu_args, log):
        self.log = log
        self.buf = ""
        self.proc = subprocess.Popen(
            qemu_args + ["-display", "none", "-monitor", "none", "-serial", "stdio"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        )
        os.set_blocking(self.proc.stdout.fileno(), False)

    def _read(self, timeout):
        ready, _, _ = select.select([self.proc.stdout], [], [], timeout)
        if not ready:
            return True
        data = self.proc.stdout.read()
        if not data:
            return False
        text = ANSI.sub("", data.decode("utf-8", "replace"))
        self.log.write(text)
        self.log.flush()
        self.buf += text
        return True

    def expect(self, patterns, timeout):
        """Waits until the console output ends in one of patterns and
        returns its index and the output up to there."""
        compiled = [re.compile(p, re.S) for p in patterns]
        deadline = time.monotonic() + timeout
        while True:
            for i, p in enumerate(compiled):
                if p.search(self.buf):
                    out, self.buf = self.buf, ""
                    return i, out
            left = deadline - time.monotonic()
            if left <= 0:
                raise ConsoleError(f"timeout waiting for {patterns}; last output: {self.buf[-300:]!r}")
            if not self._read(min(left, 1.0)):
                raise ConsoleError(f"VM exited while waiting for {patterns}")

    def send(self, line):
        self.proc.stdin.write(line.encode() + b"\n")
        self.proc.stdin.flush()

    def command(self, line, prompt, timeout=60):
        self.buf = ""
        self.send(line)
        _, out = self.expect([prompt], timeout)
        return out

    def login(self, timeout):
        self.expect([r"login: $"], timeout)
        self.send(LOGIN)
        self.expect([r"Password: $"], 30)
        self.send(PASSWORD)
        self.expect([SHELL_PROMPT], 60)

    def poweroff(self, timeout=180):
        self.send("poweroff now")
        deadline = time.monotonic() + timeout
        while self.proc.poll() is None:
            if time.monotonic() > deadline:
                raise ConsoleError("VM did not power off")
            self._read(1.0)

    def kill(self):
        if self.proc.poll() is None:
            self.proc.kill()
            self.proc.wait()


def qemu_base(disk, memory, cpus):
    return [
        "qemu-system-x86_64",
        "-enable-kvm",
        "-cpu", "host",
        "-m", memory,
        "-smp", str(cpus),
        "-drive", f"file={disk},if=virtio,format=qcow2",
    ]


def install(args, log):
    vm = Console(
        qemu_base(args.base, args.memory, args.cpus)
        + ["-cdrom", args.iso, "-boot", "d", "-nic", "user,model=virtio"],
        log,
    )
    try:
        vm.login(timeout=600)
        vm.buf = ""
        vm.send("install image")
        patterns = [p for p, _ in INSTALL_ANSWERS] + [SHELL_PROMPT]
        while True:
            i, _ = vm.expect(patterns, 900)
            if i == len(INSTALL_ANSWERS):
                break
            vm.send(INSTALL_ANSWERS[i][1])
        vm.poweroff()
    finally:
        vm.kill()


def configure(args, api_key, log):
    vm = Console(qemu_base(args.base, args.memory, args.cpus) + ["-nic", "user,model=virtio"], log)
    try:
        vm.login(timeout=600)
        vm.command("configure", CONFIG_PROMPT)
        for line in lab_config(api_key) + ["commit", "save"]:
            out = vm.command(line, CONFIG_PROMPT, timeout=300)
            if CONFIG_ERRORS.search(out):
                raise ConsoleError(f"{line!r} failed: {out.strip()}")
        vm.command("exit", SHELL_PROMPT)
        out = ANSI.sub("", vm.command("show version | no-more", SHELL_PROMPT))
        vm.poweroff()
        return "\n".join(line for line in out.splitlines() if re.match(r"[A-Z][\w ]*:", line))
    finally:
        vm.kill()


def build(args):
    if os.path.exists(args.base):
        sys.exit(f"{args.base} exists; remove it to build again")
    api_key = args.api_key or secrets.token_hex(16)
    subprocess.run(["qemu-img", "create", "-q", "-f", "qcow2", args.base, args.size], check=True)
    with open(args.log, "w") as log:
        try:
            install(args, log)
            version = configure(args, api_key, log)
        except BaseException:
            os.unlink(args.base)
            raise
    print(version.strip())
    print(f"base image: {args.base}")
    print(f"API key:    {api_key}")


def mac(seed, nic):
    return f"52:54:00:{seed:02x}:00:{nic:02x}"


def run(args):
    if args.fresh and os.path.exists(args.disk):
        os.unlink(args.disk)
    if not os.path.exists(args.disk):
        subprocess.run(
            ["qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", os.path.abspath(args.base), args.disk],
            check=True,
        )
    forwards = f"hostfwd=tcp:{args.bind}:{args.https}-:443,hostfwd=tcp:{args.bind}:{args.ssh}-:22"
    if args.segment is None:
        # Connected to nothing.
        spare = "user,id=spare,restrict=on"
    else:
        # Every VM of a segment sends to and hears the same multicast group
        # on the host's loopback.
        spare = f"socket,id=spare,mcast=230.0.0.{args.segment}:12340,localaddr=127.0.0.1"
    cmd = qemu_base(args.disk, args.memory, args.cpus) + [
        # VyOS 2026.11.26-0016-rolling makes the DUID of its DHCPv6 client
        # from the system's UUID and starts no client without one.
        "-uuid", f"00000000-0000-4000-8000-0000000000{args.mac_seed:02x}",
        # eth0: management, reachable through the forwarded ports.
        "-netdev", f"user,id=mgmt,{forwards}",
        "-device", f"virtio-net-pci,netdev=mgmt,mac={mac(args.mac_seed, 0)}",
        # eth1: free to configure.
        "-netdev", spare,
        "-device", f"virtio-net-pci,netdev=spare,mac={mac(args.mac_seed, 1)}",
    ]
    if args.background:
        cmd += [
            "-display", "none",
            "-serial", f"file:{args.disk}.console",
            "-daemonize",
            "-pidfile", f"{args.disk}.pid",
        ]
    else:
        cmd += ["-nographic"]
    os.execvp(cmd[0], cmd)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--memory", default="2G")
    parser.add_argument("--cpus", type=int, default=2)
    sub = parser.add_subparsers(dest="command", required=True)

    b = sub.add_parser("build", help="install an ISO to a base image and configure it")
    b.add_argument("--iso", required=True)
    b.add_argument("--base", required=True, help="base image to create")
    b.add_argument("--size", default="8G")
    b.add_argument("--api-key", help="HTTP API key; generated when absent")
    b.add_argument("--log", default="build.log", help="where the console output goes")
    b.set_defaults(func=build)

    r = sub.add_parser("run", help="start a VM on an overlay of a base image")
    r.add_argument("--base", required=True)
    r.add_argument("--disk", required=True, help="overlay image, created when absent")
    r.add_argument("--fresh", action="store_true", help="discard the overlay first")
    r.add_argument("--bind", default="127.0.0.1", help="host address the forwarded ports listen on")
    r.add_argument("--https", type=int, default=8443, help="host port of the VM's HTTP API")
    r.add_argument("--ssh", type=int, default=2222, help="host port of the VM's SSH")
    r.add_argument("--segment", type=int, choices=range(1, 255), metavar="N", help="shared segment eth1 joins; unconnected when absent")
    r.add_argument("--mac-seed", type=int, default=0, choices=range(256), metavar="N", help="tells the MACs of VMs apart; differs per VM of a segment")
    r.add_argument("--background", action="store_true", help="detach; writes <disk>.pid and <disk>.console")
    r.set_defaults(func=run)

    args = parser.parse_args()
    try:
        args.func(args)
    except ConsoleError as err:
        sys.exit(f"error: {err}")


if __name__ == "__main__":
    main()
