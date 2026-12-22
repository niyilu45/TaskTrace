# SPDX-License-Identifier: AGPL-3.0-or-later
"""Optional Windows collaboration integration tests (Python 3.9+, standard library).

From the source root, pass the local server executable from a trusted build:

    python portable/Test-TeamLan.py .local-build/my-build/TaskTrace-server.exe

Append --legacy-server PATH to exercise both choices of a moved-item
conflict with a second trusted build from before item routing was added.

No installation, desktop app, real accounts or Windows shares are needed. The
tests launch two to four instances of that executable on ephemeral loopback
ports. Each gets its own temporary profile, configuration, SQLite database,
credentials and attachments under .local-build. Only those children are stopped.

The fixture seeds the owner's initial manifest and binding, then uses the real
import link, HTTP API, file locks and synchronization code. A local directory
stands in for SMB. Moving it simulates loss of access. Per-item permissions are
changed in the synthetic manifest, bypassing Windows account/ACL management.
This does not test SMB transport, network latency, Windows ACLs or desktop UI.

Every operation must succeed on its first attempt, except where the scenario
explicitly requires a rejection. A failed check exits nonzero. Startup waits
only for a listener. Multiple sync passes exchange and verify peer snapshots.
"""

import argparse
import base64
import ctypes
import hashlib
import http.client
import json
import os
import re
import secrets
import socket
import sqlite3
import struct
import subprocess
import tempfile
import threading
import time
import uuid
import zlib
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, closing, contextmanager
from datetime import datetime, timezone
from itertools import permutations
from pathlib import Path

BUILD = Path(__file__).resolve().parents[1] / ".local-build"
HOST = "127.0.0.1"
SYNC = "/tasktrace/team/sync"
RESOLVE = "/tasktrace/team/conflicts/resolve"
CHECKLIST = 'data-tasktrace-comment-type="outstanding"'


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def write_json(path, value):
    path.write_text(json.dumps(value), encoding="utf-8")


def progress(author, body, editor=None):
    details = {"id": str(uuid.uuid4()), "author": author}
    if editor:
        details["editor"] = editor
    metadata = json.dumps(details).encode()
    marker = base64.urlsafe_b64encode(metadata).decode().rstrip("=")
    return f"<h3>每日进展 · 2026-12-10</h3><p>{body}</p><!--tasktrace-team:{marker}-->"


def item(key, title, note=""):
    details = ""
    if note:
        details = f'<aside data-tasktrace-outstanding-note="true" hidden><p>{note}</p></aside>'
    return (
        f'<li data-id="{key}" data-done="false" data-priority="7" data-progress="0">'
        f"{title}{details}</li>"
    )


def checklist(*items):
    return f'<h3 {CHECKLIST}>TaskTrace 遗留事项清单</h3><ul>{"".join(items)}</ul>'


def pixel(rgb):
    """Make a distinct, valid 1x1 PNG for each participant."""
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = struct.pack(">2I5B", 1, 1, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(b"\0" + bytes(rgb)))
        + chunk(b"IEND", b"")
    )


class Peer:
    def __init__(self, server, root, name):
        self.server = server
        self.name = name
        self.root = root / name
        self.data = self.root / "data"
        self.team = self.root / "teamData"
        self.database = self.data / "tasktrace.db"
        self.config = self.data / "local.yml"
        self.process = None
        self.token = None
        (self.data / "files").mkdir(parents=True)
        self.team.mkdir()
        with socket.socket() as port:
            port.bind((HOST, 0))
            self.port = port.getsockname()[1]
        self.config.write_text(
            f"""service:
  interface: "{HOST}:{self.port}"
  publicurl: "http://{HOST}:{self.port}/"
  rootpath: {json.dumps(self.data.as_posix())}
  secret: "{secrets.token_hex(32)}"
  timezone: "Asia/Shanghai"
  enableregistration: true
database:
  type: sqlite
  path: {json.dumps(self.database.as_posix())}
files:
  basepath: {json.dumps((self.data / "files").as_posix())}
mailer:
  enabled: false
log:
  enabled: false
""",
            encoding="utf-8",
        )

    def start(self):
        allowed = {"SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "SYSTEMDRIVE", "PATH"}
        env = {key: val for key, val in os.environ.items() if key.upper() in allowed}
        env.update(
            TASKTRACE_PACKAGE_ROOT=str(self.root),
            TASKTRACE_DATA_ROOT=str(self.data),
            TASKTRACE_TEAM_ROOT=str(self.team),
            USERNAME=self.name,
            USERPROFILE=str(self.root),
            APPDATA=str(self.root),
            LOCALAPPDATA=str(self.root),
            TEMP=str(self.root),
            TMP=str(self.root),
        )
        self.process = subprocess.Popen(
            [str(self.server), "--config", str(self.config)],
            cwd=self.root,
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            creationflags=subprocess.CREATE_NO_WINDOW,
        )
        deadline = time.monotonic() + 20
        while self.process.poll() is None:
            if time.monotonic() >= deadline:
                raise TimeoutError(f"{self.name}: server startup timed out")
            with socket.socket() as probe:
                probe.settimeout(0.08)
                if probe.connect_ex((HOST, self.port)) == 0:
                    break
            time.sleep(0.05)
        else:
            raise RuntimeError(f"{self.name}: server exited with {self.process.returncode}")
        check(self.database.is_file(), f"{self.name}: missing isolated database")
        if self.token is None:
            credentials = dict(username=self.name, password=secrets.token_urlsafe(24))
            self.request("POST", "/register", dict(credentials, email=self.name + "@tasktrace.test"))
            self.token = self.request("POST", "/login", credentials)["token"]
        self.request("GET", "/projects")

    def stop(self):
        if self.process is not None and self.process.poll() is None:
            self.process.terminate()
            self.process.wait(timeout=15)

    def request(self, method, path, body=None, *, status=None, previous=None, content_type=None, undo=False, confirm_share=False):
        if not content_type:
            content_type = "application/merge-patch+json" if method == "PATCH" else "application/json"
        headers = {"Content-Type": content_type}
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        if confirm_share:
            headers["X-TaskTrace-Confirm-Share"] = "true"
        if undo:
            headers["X-TaskTrace-Undo"] = "1"
        if previous is not None:
            headers["X-TaskTrace-Comment-SHA256"] = hashlib.sha256(previous.encode()).hexdigest()
        if body is not None and not isinstance(body, bytes):
            body = json.dumps(body).encode()
        check(self.process.poll() is None, f"{self.name}: server exited during test")
        with closing(http.client.HTTPConnection(HOST, self.port, timeout=32)) as connection:
            connection.request(method, "/api/v2" + path, body, headers)
            response = connection.getresponse()
            result = response.read()
            if result and "json" in response.getheader("Content-Type", ""):
                result = json.loads(result)
            expected = 200 <= response.status < 300 if status is None else response.status == status
            if not expected:
                reason = result.get("detail", "") if isinstance(result, dict) else response.reason
                raise AssertionError(f"{self.name} {method} {path}: HTTP {response.status} {reason}")
            return result

    @property
    def state(self):
        return read_json(self.data / "team-sync.json")

    @property
    def comments(self):
        return f"/tasks/{self.task_id}/comments"

    def task(self, title, parent=0):
        fields = {"title": title, "priority": 2}
        if parent:
            fields["parent_task_id"] = parent
        return self.request("POST", f"/projects/{self.project}/tasks", fields)["id"]

    def rows(self):
        return self.request("GET", self.comments + "?per_page=100&order_by=desc")["items"]

    def history(self):
        return [row["comment"] for row in self.rows()]

    def current_list(self):
        lists = [row for row in self.rows() if CHECKLIST in row["comment"]]
        check(len(lists) == 1, f"{self.name}: expected one checklist, found {len(lists)}")
        return lists[0]

    def replace_list(self, before, after, status=200, *, undo=False):
        row = self.current_list()
        check(before in row["comment"], f"{self.name}: missing text {before!r}")
        body = {"comment": row["comment"].replace(before, after)}
        return self.request(
            "PUT", f'{self.comments}/{row["id"]}', body, previous=row["comment"], status=status, undo=undo
        )

    def post(self, html, status=201):
        return self.request("POST", self.comments, {"comment": html}, status=status)

    def import_from(self, owner):
        body = dict(link=owner.link, project_id=self.project)
        result = self.request("POST", "/tasktrace/team/import", body)
        binding, = result["bindings"]
        check(not binding.get("last_error") and not result["conflicts"], "import failed")
        check(binding["link"] == owner.link and binding["share_id"] == owner.share, "wrong link")
        self.task_id = binding["root_task_id"]

    def sync(self, *, offline=False, pending=False, conflicts=0):
        result = self.request("POST", SYNC)
        check(result["username"] == self.name, f"{self.name}: wrong identity")
        binding, = result["bindings"]
        error = binding.get("last_error", "")
        if pending:
            check("未同步的修改已保留在本机" in error, f"{self.name}: missing pending notice: {error!r}")
        elif offline:
            check(
                ".tasktrace-write.lock" in error,
                f"{self.name}: unexpected outage result {error!r}",
            )
        else:
            check(not error, f"{self.name}: sync failed: {error}")
        fields = [row["field"] for row in result["conflicts"]]
        check(len(fields) == conflicts, f"{self.name}: expected {conflicts} conflicts, got {fields}")
        return result

    def upload(self, png):
        boundary = uuid.uuid4().hex
        prefix = (
            f'--{boundary}\r\nContent-Disposition: form-data; name="files"; filename="photo.png"'
            '\r\nContent-Type: image/png\r\n\r\n'
        )
        result = self.request(
            "POST", f"/tasks/{self.task_id}/attachments",
            prefix.encode() + png + f"\r\n--{boundary}--\r\n".encode(),
            content_type="multipart/form-data; boundary=" + boundary,
        )
        uploaded, = result["success"]
        return f'<img src="/api/v1/tasks/{self.task_id}/attachments/{uploaded["id"]}">'

    def check_image(self, html, expected):
        path, = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", html)
        check(path.startswith(f"/tasks/{self.task_id}/"), f"{self.name}: wrong task in image URL")
        check(self.request("GET", path) == expected, f"{self.name}: wrong image content")
        return path


def seed_owner(owner, members):
    """Replace only the share setup that normally requires Windows permissions."""
    private = owner.task("Private parent")
    owner.task_id = owner.task("Shared", private)
    child = owner.task("Child", owner.task_id)
    owner.task("Private sibling", private)
    owner.share = str(uuid.uuid4())
    owner.folder = owner.team / "tasks" / owner.share
    owner.folder.mkdir(parents=True)
    secret = secrets.token_urlsafe(32)
    common = dict(share_id=owner.share, owner=owner.name, members=members)
    permissions = [
        dict(username=name, read=True, write=name != "readonly", owner=name == owner.name)
        for name in members
    ]
    base = {
        key: dict(title=title, description="", done=False, status="to-do",
                  completion_known=True, outstanding="")
        for key, title in (("root", "Shared"), ("child", "Child"))
    }
    now = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
    manifest = dict(
        **common, schema=1, root_node="root", permissions=dict(root=permissions, child=permissions),
        base=base, token_hash=hashlib.sha256(secret.encode()).hexdigest(), created=now, updated=now,
    )
    binding = dict(
        **common, secret=secret, repository=str(owner.team), root_task_id=owner.task_id,
        project_id=owner.project, node_tasks={"root": owner.task_id, "child": child},
        base=base, notify=True,
    )
    write_json(owner.folder / "manifest.json", manifest)
    state = dict(schema=1, device_id=str(uuid.uuid4()), bindings=[binding])
    write_json(owner.data / "team-sync.json", state)
    link = owner.sync()["bindings"][0]["link"]
    payload = link.split("tasktrace-team://import/", 1)[1]
    address = json.loads(base64.urlsafe_b64decode(payload + "==="))
    for path in [address["repository"], *address.get("repositories", [])]:
        check(Path(path) == owner.team, "refusing a link outside the temporary repository")
    return link


@contextmanager
def clients(server, *members, contend_import=False):
    with ExitStack() as stack:
        directory = stack.enter_context(tempfile.TemporaryDirectory(prefix="test-team-", dir=BUILD))
        peers = []
        for index, name in enumerate(("alice", *members)):
            peer = Peer(server, Path(directory), name)
            stack.callback(peer.stop)
            peer.start()
            peer.project = peer.request("POST", "/projects", {"title": name})["id"]
            # Ensure a task ID copied literally fails on another device.
            for slot in range(index * 3):
                peer.task(f"Private {slot}")
            peers.append(peer)
        owner = peers[0]
        owner.link = seed_owner(owner, [peer.name for peer in peers])
        for peer in peers[1:]:
            if contend_import:
                during_local_write(owner, peer, peer.import_from, owner)
            else:
                peer.import_from(owner)
        check(len({p.state["device_id"] for p in peers}) == len(peers), "duplicate device ID")
        for peer in peers:
            nodes = peer.state["bindings"][0]["node_tasks"]
            check(set(nodes) == {"root", "child"}, "private ancestor or sibling imported")
            root = peer.request("GET", f"/tasks/{peer.task_id}")
            child = peer.request("GET", f'/tasks/{nodes["child"]}')
            check(root["title"] == "Shared" and child["title"] == "Child", "wrong imported tasks")
            check(root["priority"] == (2 if peer is owner else 3), "priority leaked across devices")
            peer.sync()
        yield peers


def exchange(*peers):
    """Publish concurrently, then let each device read the other devices' writes."""
    gate = threading.Barrier(len(peers))

    def publish(peer):
        gate.wait(timeout=10)
        peer.sync()

    with ThreadPoolExecutor(max_workers=len(peers)) as pool:
        list(pool.map(publish, peers))
    for peer in reversed(peers):
        peer.sync()


def during_local_write(owner, member, operation, *args):
    """Force a WAL commit between the HTTP request and its first local write."""
    with closing(sqlite3.connect(member.database, timeout=3)) as writer:
        writer.execute("BEGIN IMMEDIATE")
        # A private task exists even before the member's initial import.
        changed = writer.execute("UPDATE tasks SET updated=updated+1 WHERE id=(SELECT min(id) FROM tasks)")
        check(changed.rowcount == 1, "local writer did not change a task")
        with ThreadPoolExecutor(max_workers=1) as pool:
            pending = pool.submit(operation, *args)
            lock = owner.folder / ".tasktrace-write.lock"
            deadline = time.monotonic() + 3
            while not lock.exists() and not pending.done() and time.monotonic() < deadline:
                time.sleep(0.01)
            time.sleep(0.15)
            waiting = lock.exists() and not pending.done()
            writer.commit()
            pending.result()
            check(waiting, f"{operation.__name__} did not wait under the share lock")


def test_sqlite_writer(server):
    with clients(server, "bob", contend_import=True) as (owner, member):
        owner.post(checklist(item("one", "pending")))
        owner.sync()
        during_local_write(owner, member, member.sync)
        check("pending" in member.current_list()["comment"], "first sync lost incoming change")

        nodes = member.state["bindings"][0]["node_tasks"]
        owner.replace_list("pending", "reconnected")
        owner.sync()
        during_local_write(owner, member, member.import_from, owner)
        check(member.state["bindings"][0]["node_tasks"] == nodes, "reimport duplicated tasks")
        check("reconnected" in member.current_list()["comment"], "reimport lost incoming change")


def verify_images(peers, pictures):
    for peer in peers:
        history = peer.history()
        html = peer.current_list()["comment"]
        for author, picture in zip(peers, pictures):
            name = author.name
            reports = [c for c in history if "每日进展" in c and f"report-{name}" in c]
            check(len(reports) == 1, f"{peer.name}: missing or duplicate report from {name}")
            peer.check_image(reports[0], picture)
            blocks = re.findall(f'<li[^>]*data-id="{name}"[^>]*>(.*?)</li>', html, re.S)
            check(
                len(blocks) == 1 and f"{name} note" in blocks[0],
                f"{peer.name}: wrong note from {name}",
            )
            peer.check_image(blocks[0], picture)
            count = sum(f'data-item-id="{name}"' in c for c in history)
            check(count == 1, f"{peer.name}: {count} activity records for {name}")


def test_retry_outstanding_upload(server):
    """Overlapping retries of one generated picture must not create extra files."""
    with clients(server, "bob") as peers:
        owner, member = peers
        picture = pixel((43, 23, 79))
        other = pixel((39, 99, 50))
        name = f"tasktrace-progress-{uuid.uuid4()}.png"

        def upload(filename=name, data=picture, target=member.task_id):
            boundary = uuid.uuid4().hex
            prefix = (
                f'--{boundary}\r\nContent-Disposition: form-data; name="files"; filename="{filename}"'
                '\r\nContent-Type: image/png\r\n\r\n'
            )
            result = member.request(
                "POST", f"/tasks/{target}/attachments",
                prefix.encode() + data + f"\r\n--{boundary}--\r\n".encode(),
                content_type="multipart/form-data; boundary=" + boundary,
            )
            row, = result["success"]
            return row["id"]

        with ThreadPoolExecutor(max_workers=3) as pool:
            ids = list(pool.map(upload, [name] * 3))
        check(len(set(ids)) == 1, f"same pending upload returned multiple ids {ids}")
        check(len(member.request("GET", f"/tasks/{member.task_id}/attachments")["items"]) == 1,
              "a retry left extra files in the attachment list")
        html = f'<img src="/api/v1/tasks/{member.task_id}/attachments/{ids[0]}">'
        member.post(checklist(item("photo", "Pending upload", html)))
        exchange(*peers)
        member.stop()
        member.start()
        check(upload() == ids[0], "restart lost the upload receipt")
        for peer in peers:
            peer.check_image(peer.current_list()["comment"], picture)
        check(len(picture) == len(other), "expected equal-length fixtures")
        different = upload(data=other)
        check(different != ids[0], "same name and length merged different image bytes")
        check(member.request("GET", f"/tasks/{member.task_id}/attachments/{different}") == other,
              "second image has wrong bytes")
        check(upload() == ids[0], "same-length upload shadowed a matching file")
        check(upload("photo.png") != upload("photo.png"), "normal attachments were unexpectedly reused")
        check(upload(target=member.task("Independent")) != ids[0], "receipt leaked into another task")


def test_images_and_restart(server):
    pictures = [pixel(rgb) for rgb in ((180, 105, 120), (55, 90, 185), (15, 120, 24))]
    with clients(server, "bob", "carol") as peers:
        for peer, picture in zip(peers, pictures):
            name = peer.name
            graphic = peer.upload(picture)
            peer.post(progress(name, f"report-{name}" + graphic))
            peer.post(checklist(item(name, f"{name} issue", f"{name} note" + graphic)))
        exchange(*peers)
        verify_images(peers, pictures)
        for peer in peers:
            peer.stop()
        for peer in peers:
            peer.start()
            peer.sync()
        verify_images(peers, pictures)


def test_retry_published_child(server):
    """The owner's edits between an interrupted publish and its retry must survive."""
    with clients(server, "bob", "carol") as peers:
        owner, member, _ = peers
        first = member.task("First child", member.task_id)
        second = member.task("Second child", first)
        member.request("POST", f"/tasks/{second}/comments", {"comment": progress("bob", "New report")})
        # Windows permits reading but prevents the final atomic state-file replacement.
        with (member.data / "team-sync.json").open("rb"):
            member.request("POST", SYNC, status=500)
        member.stop()
        owner.sync()
        shared = owner.state["bindings"][0]["node_tasks"]
        published = {
            owner.request("GET", f"/tasks/{tid}")["title"]: node for node, tid in shared.items()
        }
        check(len(shared) == 4, "interrupted transaction never reached the other computer")
        a, b = published["First child"], published["Second child"]
        owner.request("PATCH", f"/tasks/{shared[a]}", {"title": "Owner revision"})
        owner.sync()
        member.start()
        member.request("PATCH", f"/tasks/{first}", {"description": "Independent edit"})
        exchange(*peers)
        for peer in peers:
            ids = peer.state["bindings"][0]["node_tasks"]
            check(set(ids) == set(shared), f"{peer.name}: duplicated children after retry")
            row = peer.request("GET", f"/tasks/{ids[a]}")
            check(row["title"] == "Owner revision" and "Independent edit" in row["description"],
                  f"{peer.name}: retry replaced another member's edit")
            rows = peer.request("GET", f"/tasks/{ids[b]}/comments")["items"]
            check(sum("New report" in r["comment"] for r in rows) == 1, "report lost or repeated")
        ids = member.state["bindings"][0]["node_tasks"]
        check((first, second) == (ids[a], ids[b]), "retry detached the original children")


def test_retry_independent_identical_titles(server):
    """A retry is one task, but two independent creations with the same title stay distinct."""
    with clients(server, "bob", "carol") as peers:
        children = []
        for peer in peers:
            tid = peer.task("Same title", peer.task_id)
            report = progress(peer.name, "entry-" + peer.name)
            peer.request("POST", f"/tasks/{tid}/comments", {"comment": report})
            children.append(tid)
        for peer in peers[1:]:
            with (peer.data / "team-sync.json").open("rb"):
                peer.request("POST", SYNC, status=500)
        peers[0].sync()
        exchange(*peers)
        exchange(*peers)
        shared = peers[0].state["bindings"][0]["node_tasks"]
        check(len(shared) == 5, "wrong task count after two interrupted publishes")
        for peer, child in zip(peers, children):
            ids = peer.state["bindings"][0]["node_tasks"]
            check(set(ids) == set(shared) and child in ids.values(), "lost or duplicated a child")
            history = set()
            for node in set(ids) - {"root", "child"}:
                row, = peer.request("GET", f"/tasks/{ids[node]}/comments")["items"]
                name, = [p.name for p in peers if "entry-" + p.name in row["comment"]]
                if ids[node] == child:
                    check(name == peer.name, "local child reassigned to another member")
                history.add(name)
            check(len(history) == 3, "reports on different tasks were combined")


def test_retry_child_conflict(server):
    """Only two real edits to the very same field need a choice on recovery."""
    with clients(server, "bob") as (owner, member):
        child = member.task("Original", member.task_id)
        with (member.data / "team-sync.json").open("rb"):
            member.request("POST", SYNC, status=500)
        owner.sync()
        shared = owner.state["bindings"][0]["node_tasks"]
        node, = set(shared) - {"root", "child"}
        owner.request("PATCH", f"/tasks/{shared[node]}", {"title": "Owner edit"})
        owner.sync()
        member.request("PATCH", f"/tasks/{child}", {"title": "Member edit"})
        conflict = expect_title_conflict(member, "Owner edit", "Member edit")
        resolve_choice(member, conflict, "Member edit")
        exchange(owner, member)
        for peer in (owner, member):
            ids = peer.state["bindings"][0]["node_tasks"]
            check(set(ids) == set(shared), "duplicate child after resolution")
            check(peer.request("GET", f"/tasks/{ids[node]}")["title"] == "Member edit",
                  "resolution lost on retry")


def test_retry_failed_import(server):
    """After a failed import SQLite can reuse a task ID for a private task."""
    with clients(server, "bob") as (owner, _):
        png = pixel((127, 18, 0))
        owner.post(progress("alice", "Attached " + owner.upload(png)))
        owner.sync()
        missing = owner.folder / "attachments" / hashlib.sha256(png).hexdigest()
        displaced = missing.with_name("temporarily-unavailable")
        missing.rename(displaced)
        peer = Peer(server, owner.root / "new-device", "bob")
        try:
            peer.start()
            peer.request("POST", SYNC)
            device = peer.state["device_id"]
            peer.project = peer.request("POST", "/projects", {"title": "Target"})["id"]
            body = {"link": owner.link, "project_id": peer.project}
            failure = peer.request("POST", "/tasktrace/team/import", body, status=422)
            check("read shared attachment" in str(failure), "expected an unavailable shared attachment")
            displaced.rename(missing)
            private = peer.task("Unrelated personal task")
            peer.stop()
            peer.start()
            peer.import_from(owner)
            exchange(owner, peer)
            check(peer.state["device_id"] == device, "device identity changed")
            check(private not in peer.state["bindings"][0]["node_tasks"].values(), "private task imported")
            check(peer.request("GET", f"/tasks/{private}")["title"] == "Unrelated personal task",
                  "private task overwritten")
            check(set(owner.state["bindings"][0]["node_tasks"]) == {"root", "child"}, "private task shared")
            report, = [r for r in peer.history() if "Attached" in r]
            peer.check_image(report, png)
        finally:
            peer.stop()


def test_published_before_revocation(server):
    """A report already published must be readable even if its author loses access first."""
    with clients(server, "bob", "carol") as (owner, writer, reader):
        image = pixel((120, 60, 10))
        writer.post(progress(writer.name, "Before revocation " + writer.upload(image)))
        writer.sync()
        owner.request("PUT", "/tasktrace/team/permissions", {
            "task_id": owner.task_id, "share_id": owner.share,
            "permissions": [{"username": writer.name, "read": False, "write": False}],
        })
        writer.request("POST", SYNC)
        writer.request("GET", f"/tasks/{writer.task_id}", status=404)
        reader.sync()
        owner.sync()
        for peer in (reader, owner):
            row, = [r for r in peer.history() if "Before revocation" in r]
            peer.check_image(row, image)
        exchange(owner, reader)
        for peer in (reader, owner):
            row, = [r for r in peer.history() if "Before revocation" in r]
            peer.check_image(row, image)


def test_published_comment_access(server):
    """Downgrade under the share lock before the owner pulls the member's changes."""
    with clients(server, "bob") as (owner, member):
        member.post("<p>Discussion before</p>")
        member.post(progress(member.name, "Deleted daily progress"))
        member.post("<p>Deleted discussion</p>")
        exchange(member, owner)

        def change(peer, before, after=None):
            row, = [r for r in peer.rows() if before in r["comment"]]
            body = {"comment": row["comment"].replace(before, after)} if after else None
            peer.request("PUT" if body else "DELETE", f'{peer.comments}/{row["id"]}', body,
                         previous=row["comment"])

        change(member, "Discussion before", "Member edit")
        change(member, "Deleted daily progress")
        change(member, "Deleted discussion")
        member.post(progress(member.name, "Authorized progress"))
        member.post("<p>Authorized discussion</p>")
        member.sync()
        change(owner, "Discussion before", "Owner edit")

        # Revoking both flags exercises the real, locked permission writer
        # without asking Windows for any share or elevation. The test fixture
        # then restores read access alone without granting new write access.
        owner.request("PUT", "/tasktrace/team/permissions", {
            "task_id": owner.task_id, "share_id": owner.share,
            "permissions": [{"username": member.name, "read": False, "write": False}],
        })
        change_access(owner, member, "root", False)
        member.sync()
        owner.sync()
        member.sync()

        def verify(peer):
            history = peer.history()
            for text in ("Deleted daily progress", "Deleted discussion", "Discussion before"):
                check(not any(text in row for row in history), f"{peer.name}: old comment returned: {text}")
            for text in ("Authorized progress", "Authorized discussion", "Member edit", "Owner edit"):
                check(sum(row.count(text) for row in history) == 1, f"{peer.name}: lost or repeated {text}")

        verify(owner)
        verify(member)
        member.post("<p>Blocked</p>", status=403)
        member.request("DELETE", f"/tasks/{member.task_id}")
        member.request("POST", SYNC)
        member.import_from(owner)
        verify(member)
        change_access(owner, member, "root", True)
        exchange(member, owner)
        verify(member)
        verify(owner)


def test_reconnect_without_peer_snapshot(server):
    """A restored destination can lack a device's actor file but retain its field receipts."""
    import shutil

    with clients(server, "bob", "carol") as peers:
        owner, unchanged, writer = peers
        owner.post(checklist(item("keep", "Preserve"), item("one", "Original", "Old note")))
        exchange(*peers)
        restored = owner.root / "other-teamData"
        excluded = [peer.state["device_id"] + ".json" for peer in (unchanged, writer)]
        shutil.copytree(owner.team, restored, ignore=shutil.ignore_patterns(*excluded))
        link = reconnected_link(owner, restored)
        reconnect_peer(owner, link, restored)
        remove_item(owner, "one")
        change_task(owner, title="Owner revision")
        owner.sync()

        # The old endpoint accepted a real local edit. It must be compared
        # with the deletion even after several successful old-endpoint polls.
        writer.replace_list("Old note", "Separate edit")
        writer.sync()
        writer.sync()
        reconnect_peer(unchanged, link, restored)
        exchange(owner, unchanged)
        for peer in (owner, unchanged):
            check_task(peer, title="Owner revision")
            html = peer.current_list()["comment"]
            check("Preserve" in html and 'data-id="one"' not in html,
                  f"{peer.name}: a stale item returned after a path change")

        conflict, = reconnect_peer(writer, link, restored, conflicts=1)
        check(conflict["field"] == "outstanding:one", "wrong reconnect conflict")
        for peer in (writer, owner, unchanged):
            conflict, = peer.sync(conflicts=1)["conflicts"]
            choices = [opt["value"] for opt in conflict["options"]]
            check(len(choices) == 2 and "" in choices and any("Separate edit" in v for v in choices),
                  f"{peer.name}: an acknowledged edit or removal was lost during reconnect")
            check(all("data-tasktrace-removed-base" not in v for v in choices),
                  "a comparison marker became an editable item")
        resolve_choice(unchanged, conflict, "")
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check("Preserve" in html and 'data-id="one"' not in html,
                      f"{peer.name}: a removed item returned after choosing deletion")


def test_reconnect_after_source_disappears(server):
    """Recover a published deletion or an unsent one, never infer deletion of an unseen row."""
    import shutil

    for publish_delete in (False, True):
        with clients(server, "bob") as peers:
            owner, writer = peers
            writer.post("<p>Published before copying</p>")
            writer.sync()
            restored = owner.root / "other-teamData"
            shutil.copytree(owner.team, restored)
            link = reconnected_link(owner, restored)
            reconnect_peer(owner, link, restored)
            owner.post("<p>Only visible at destination</p>")
            owner.sync()
            row, = [r for r in writer.rows() if "Published before copying" in r["comment"]]
            writer.request("DELETE", f'{writer.comments}/{row["id"]}', previous=row["comment"])
            if publish_delete:
                writer.sync()
                journal = read_json(next((writer.data / "team-sync-recovery").glob("*.json")))
                deleted, = journal["reconnect_deleted"]["root"]
                check(deleted["deleted"] and not deleted["body"], "deletion checkpoint kept a body")
            owner.folder.rename(owner.folder.with_name("disconnected"))
            writer.stop()
            writer.start()
            reconnect_peer(writer, link, restored)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    history = peer.history()
                    check(not any("Published before copying" in c for c in history),
                          f"{peer.name}: a deleted comment was revived")
                    check(sum("Only visible at destination" in c for c in history) == 1,
                          f"{peer.name}: destination-only comment was lost or duplicated")


def reconnected_link(owner, directory):
    address = json.loads(base64.urlsafe_b64decode(owner.link.split("/")[-1] + "==="))
    address["repository"] = str(directory)
    address["repositories"] = []
    data = base64.urlsafe_b64encode(json.dumps(address).encode()).rstrip(b"=").decode()
    return "tasktrace-team://import/" + data


def reconnect_peer(peer, link, directory, *, conflicts=0):
    body = dict(link=link, project_id=peer.project)
    result = peer.request("POST", "/tasktrace/team/import", body)
    binding, = result["bindings"]
    check(not binding.get("last_error") and len(result["conflicts"]) == conflicts,
          f"{peer.name}: unexpected reconnect error or conflict")
    check(Path(peer.state["bindings"][0]["repository"]) == directory, "wrong reconnect directory")
    check(peer.task_id == binding["root_task_id"], "reconnect created a duplicate task")
    return result["conflicts"]


def test_reconnect_twice_same_route(server):
    """A committed visit must advance the common base before the next reconnect."""
    import shutil

    with clients(server, "bob") as peers:
        owner, member = peers
        owner.post(checklist(item("keep", "Preserve"), item("one", "Original")))
        exchange(*peers)
        restored = owner.root / "other-teamData"
        shutil.copytree(owner.team, restored)
        link = reconnected_link(owner, restored)
        for peer in peers:
            reconnect_peer(peer, link, restored)
        change_task(member, title="Already accepted")
        member.replace_list("Original", "Already accepted item")
        exchange(*peers)
        exchange(*peers)
        reconnect_peer(member, owner.link, owner.team)
        member.sync()
        change_task(owner, title="Current title")
        remove_item(owner, "one")
        owner.sync()
        owner.sync()
        reconnect_peer(member, link, restored)
        exchange(*peers)
        for peer in peers:
            check_task(peer, title="Current title")
            html = peer.current_list()["comment"]
            check("Preserve" in html and 'data-id="one"' not in html,
                  f"{peer.name}: the first visit's baseline caused a regression")


def share_parent_for_notifications(owner, sync):
    # Simulate sharing the previously private parent without an SMB permission prompt.
    owner.stop()
    with closing(sqlite3.connect(owner.database.as_uri() + "?mode=ro", uri=True)) as db:
        ids = dict(db.execute("SELECT title, id FROM tasks WHERE project_id=?", (owner.project,)))
    nodes = dict(parent="Private parent", shared="Shared", inner="Child", sibling="Private sibling")
    mapping = {node: ids[title] for node, title in nodes.items()}
    share = str(uuid.uuid4())
    secret = secrets.token_urlsafe(32)
    folder = owner.team / "tasks" / share
    folder.mkdir(parents=True)
    manifest = read_json(owner.folder / "manifest.json")
    base = {key: dict(manifest["base"]["root"], title=title) for key, title in nodes.items()}
    manifest.update(
        share_id=share, root_node="parent", base=base,
        token_hash=hashlib.sha256(secret.encode()).hexdigest(),
        permissions={node: manifest["permissions"]["root"] for node in nodes},
    )
    write_json(folder / "manifest.json", manifest)
    state = owner.state
    state["bindings"].append(dict(
        share_id=share, owner=owner.name, members=manifest["members"], secret=secret,
        repository=str(owner.team), root_task_id=mapping["parent"], project_id=owner.project,
        node_tasks=mapping, base=base, notify=True,
    ))
    write_json(owner.data / "team-sync.json", state)
    owner.start()
    parent, = [b for b in sync(owner)["bindings"] if b["share_id"] == share]
    return share, folder, mapping, parent


def test_overlapping_share_notifications(server):
    """A report on one task shared via both its own and its parent's link is one event."""
    def sync(peer):
        status = peer.request("POST", SYNC)
        check(len(status["bindings"]) == 2 and not status["conflicts"], "overlap sync failed")
        for binding in status["bindings"]:
            check(not binding.get("last_error"), f"{peer.name}: {binding.get('last_error')}")
        return status

    with clients(server, "bob") as (owner, member):
        share, folder, mapping, parent = share_parent_for_notifications(owner, sync)

        # Mark a report read before importing the other link.
        path = f'/tasks/{mapping["inner"]}/comments'
        owner.request("POST", path, {"comment": progress(owner.name, "same report")})
        sync(owner)
        first, = member.sync()["notifications"]
        event = first["id"]
        actions = "/tasktrace/team/notifications/"
        history = "/tasktrace/notifications/history"
        member.request("POST", actions + "read", {"ids": [event]})
        member.request("POST", "/tasktrace/team/import", dict(link=parent["link"], project_id=member.project))
        one, = sync(member)["notifications"]
        check(one["id"] == event and one["read"] and one["comment_id"], "read receipt lost")
        duplicate_path = folder / "notifications" / member.name / (event + ".json")
        duplicate = read_json(duplicate_path)
        check(duplicate["node_id"] == "inner", "missing parent-link notification fixture")
        # The first link loses access. The second must stay readable on its own.
        change_access(owner, member, "child", False, readable=False)
        visible, = sync(member)["notifications"]
        check(visible["share_id"] == share and visible["read"], "revoked link won")
        cleared = member.request("POST", actions + "delete", {"ids": [event]})
        check(not cleared["notifications"], "delete left a duplicate")
        archived, = member.request("GET", history)
        check(archived["team"]["share_id"] == share, "archive did not use the readable route")
        change_access(owner, member, "child", True)
        write_json(duplicate_path, duplicate)
        check(not sync(member)["notifications"], "old share replay revived a cleared event")
        verify_notice_alternate_route(owner, member, folder, event, sync)
        # Matching text is never sufficient to combine two different reports.
        owner.request("POST", path, {"comment": progress(owner.name, "same report")})
        sync(owner)
        second, = sync(member)["notifications"]
        check(second["id"] != event and not second["read"], "independent report was collapsed")
        cleared = member.request("POST", actions + "delete", {"ids": []})
        check(not cleared["notifications"], "clear all left an event")
        rows = member.request("GET", history)
        check(len(rows) == 2 and {r["team"]["id"] for r in rows} == {event, second["id"]},
              "missing or duplicate history after clear all")


def add_other_share(owner, member):
    other = owner.task("Other project work")
    state = owner.state
    original, = state["bindings"]
    share = str(uuid.uuid4())
    folder = owner.team / "tasks" / share
    folder.mkdir(parents=True)
    manifest = read_json(owner.folder / "manifest.json")
    base = {"root": dict(manifest["base"]["root"], title="Other project work")}
    manifest.update(share_id=share, root_node="root", base=base, permissions={"root": manifest["permissions"]["root"]})
    write_json(folder / "manifest.json", manifest)
    state["bindings"].append({
        "owner": owner.name, "members": original["members"], "repository": str(owner.team),
        "share_id": share, "secret": original["secret"], "root_task_id": other, "project_id": owner.project,
        "node_tasks": {"root": other}, "base": base, "notify": True,
    })
    write_json(owner.data / "team-sync.json", state)
    status = owner.request("POST", SYNC)
    binding, = [b for b in status["bindings"] if b["share_id"] == share]
    result = member.request("POST", "/tasktrace/team/import", dict(link=binding["link"], project_id=member.project))
    received, = [b for b in result["bindings"] if b["share_id"] == share]
    return other, received["root_task_id"], folder


def test_delete_pending_lock(server):
    """A lock awaiting its last Windows handle must not cause a permissions error."""
    from ctypes import wintypes as win

    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.CreateFileW.argtypes = (
        win.LPCWSTR, win.DWORD, win.DWORD, win.LPVOID, win.DWORD, win.DWORD, win.HANDLE
    )
    kernel.CreateFileW.restype = win.HANDLE
    kernel.SetFileInformationByHandle.argtypes = (win.HANDLE, win.DWORD, win.LPVOID, win.DWORD)
    kernel.SetFileInformationByHandle.restype = win.BOOL
    kernel.CloseHandle.argtypes = (win.HANDLE,)
    invalid = win.HANDLE(-1).value

    with clients(server, "bob") as (owner, member):
        change_task(owner, title="After lock release")
        owner.sync()
        lock = owner.folder / ".tasktrace-write.lock"
        check(BUILD in lock.resolve().parents, "lock is outside the test folder")
        with lock.open("x", encoding="ascii", newline="\n") as output:
            output.write(f"{uuid.uuid4()}\n{time.time_ns()}\n")

        with ThreadPoolExecutor(max_workers=1) as pool:
            # OPEN_EXISTING, DELETE | GENERIC_READ, and allow read/write/delete sharing.
            handle = kernel.CreateFileW(str(lock), 0x80010000, 7, None, 3, 0x80, None)
            if handle == invalid:
                raise ctypes.WinError(ctypes.get_last_error())
            try:
                # FileDispositionInfo requests classic delete-on-close, without POSIX semantics.
                pending = win.BOOL(1)
                if not kernel.SetFileInformationByHandle(handle, 4, ctypes.byref(pending), ctypes.sizeof(pending)):
                    raise ctypes.WinError(ctypes.get_last_error())
                attempt = pool.submit(member.sync)
                time.sleep(0.30)
                early = attempt.done()
            finally:
                kernel.CloseHandle(handle)
            attempt.result(timeout=15)
            check(not early, "sync returned before the delete-pending lock was released")
            title = member.request("GET", f"/tasks/{member.task_id}")["title"]
            check(title == "After lock release", "sync did not pull changes after lock release")


def test_busy_share_retry(server):
    """Attempt every available share and wait for only busy shares outside SQLite."""
    with clients(server, "bob") as (owner, member):
        other, received, folder = add_other_share(owner, member)
        for index, locked in enumerate((folder, owner.folder)):
            value = f"Revision {index}"
            change_task(owner, title=value)
            owner.request("PATCH", f"/tasks/{other}", {"title": value})
            owner.request("POST", SYNC)
            lock = locked / ".tasktrace-write.lock"
            ready, busy = (member.task_id, received) if index == 0 else (received, member.task_id)
            with ThreadPoolExecutor(max_workers=2) as pool:
                # A different member is publishing, with the busy task first or last.
                lock.write_text("other-writer")
                try:
                    endpoint = SYNC if index == 0 else SYNC + "?compact=true"
                    attempt = pool.submit(member.request, "POST", endpoint)
                    deadline = time.monotonic() + 5
                    while member.request("GET", f"/tasks/{ready}")["title"] != value:
                        check(time.monotonic() < deadline, "busy task held up an unrelated merge")
                        time.sleep(0.03)
                    check(not attempt.done(), "sync skipped a contended task without retrying")
                    check(member.request("GET", f"/tasks/{busy}")["title"] != value, "lock was ignored")
                    report = progress("bob", f"Saved while waiting {index}")
                    write = pool.submit(member.request, "POST", f"/tasks/{ready}/comments", {"comment": report})
                    write.result(timeout=3)
                    check(not attempt.done(), "local save had to wait for synchronization to finish")
                finally:
                    lock.unlink()
                status = attempt.result(timeout=5)
            check(len(status["bindings"]) == 2, "retry omitted a completed share")
            check(not any(b.get("last_error") for b in status["bindings"]), "temporary lock became an error")
            check(member.request("GET", f"/tasks/{busy}")["title"] == value, "busy share stayed stale")
            member.request("POST", SYNC)
            owner.request("POST", SYNC)
            target = owner.task_id if index == 0 else other
            rows = owner.request("GET", f"/tasks/{target}/comments")["items"]
            check(sum(f"Saved while waiting {index}" in r["comment"] for r in rows) == 1,
                  "a write during retry was lost or repeated")


def move_tree(peer, child, parent, *, project=None, status=None, confirm=False):
    project = project or peer.project
    with closing(sqlite3.connect(peer.database.as_uri() + "?mode=ro", uri=True)) as conn:
        view, = conn.execute("SELECT id FROM project_views WHERE project_id=? ORDER BY id LIMIT 1",
                             (project,)).fetchone()
    body = dict(project_id=project, project_view_id=view, parent_id=parent)
    return peer.request("POST", f"/tasks/{child}/move", body, status=status, confirm_share=confirm)


def test_share_personal_subtree(server):
    """Only explicit consent can attach existing personal history to a collaboration."""
    with clients(server, "bob", "carol") as peers:
        owner, member, reviewer = peers
        parent = member.state["bindings"][0]["node_tasks"]["child"]
        new_parent = member.task("Pending shared child", parent)
        private = member.task("Personal tree")
        nested = member.task("Personal nested", private)
        image = pixel((3, 40, 200))
        original = member.task_id
        member.task_id = private
        member.post(progress(member.name, "Personal report " + member.upload(image)))
        member.task_id = original
        for target in (parent, new_parent):
            failure = move_tree(member, private, target, status=409)
            check(failure["code"] == 4100, "missing share confirmation")
            for child, other, kind in ((private, target, "parenttask"), (target, private, "subtask")):
                member.request("POST", f"/tasks/{child}/relations",
                               dict(other_task_id=other, relation_kind=kind), status=409)
        exchange(*peers)
        for peer in peers:
            ids = peer.state["bindings"][0]["node_tasks"]
            check(len(ids) == 3, "unconfirmed personal tasks published")
            if peer is member:
                check(private not in ids.values() and nested not in ids.values(), "private tree attached")
            for tid in ids.values():
                check("Personal" not in peer.request("GET", f"/tasks/{tid}")["title"], "private title shared")
        check(not (owner.folder / "attachments" / hashlib.sha256(image).hexdigest()).exists(),
              "unconfirmed image published")
        move_tree(member, private, parent, confirm=True)
        exchange(*peers)
        for peer in (owner, reviewer):
            ids = peer.state["bindings"][0]["node_tasks"]
            check(len(ids) == 5, "confirmed move did not share the full tree")
            tasks = {peer.request("GET", f"/tasks/{tid}")["title"]: tid for tid in ids.values()}
            check("Personal nested" in tasks, "missing descendant")
            peer.task_id = tasks["Personal tree"]
            row, = [c for c in peer.history() if "Personal report" in c]
            peer.check_image(row, image)


def test_share_move_boundaries(server):
    """Changing one's own local placement must not transfer tasks to a second team."""
    with clients(server, "bob") as (owner, member):
        other, target, _ = add_other_share(owner, member)
        child = member.state["bindings"][0]["node_tasks"]["child"]
        failure = move_tree(member, child, target, confirm=True, status=409)
        check(failure["code"] == 4091, "independent shares cannot be joined by confirming a move")
        for left, right, kind in ((child, target, "parenttask"), (target, child, "subtask")):
            member.request("POST", f"/tasks/{left}/relations", dict(other_task_id=right, relation_kind=kind),
                           status=409)
        local = member.request("POST", "/projects", {"title": "Personal project"})["id"]
        parent = member.request("POST", f"/projects/{local}/tasks", {"title": "Personal parent"})["id"]
        move_tree(member, child, parent, project=local)
        added = member.request("POST", f"/projects/{local}/tasks",
                               {"title": "Only for original share", "parent_task_id": child})["id"]
        move_tree(member, parent, target, confirm=True, status=409)
        for peer in (member, owner, member):
            result = peer.request("POST", SYNC)
            check(not result["conflicts"] and not any(b.get("last_error") for b in result["bindings"]),
                  "personal placement caused a conflict")
        owned = owner.state["bindings"]
        one, = [b for b in owned if b["root_task_id"] == owner.task_id]
        two, = [b for b in owned if b["root_task_id"] == other]
        check(len(one["node_tasks"]) == 3 and len(two["node_tasks"]) == 1, "share scopes crossed")
        check(member.request("GET", f"/tasks/{added}")["project_id"] == local, "local project lost")
        check(owner.request("GET", f'/tasks/{one["node_tasks"]["child"]}')["project_id"] == owner.project,
              "local placement changed another member's project")


def test_subtree_undo_preserves_deleted_comments(server):
    """A paused branch must carry deletes even while their author is offline."""
    def child(peer):
        return peer.state["bindings"][0]["node_tasks"]["child"]

    def notes(peer):
        return peer.request("GET", f"/tasks/{child(peer)}/comments")["items"]

    def visible(peer):
        comments = [row["comment"] for row in notes(peer)]
        check(not any("Withdrawn" in body for body in comments), f"{peer.name}: revived comment")
        check(sum("Keep this" in body for body in comments) == 1, f"{peer.name}: lost sibling")

    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        path = f"/tasks/{child(writer)}/comments"
        for body in ("<p>Keep this</p>", "<p>Withdrawn comment</p>", progress(writer.name, "Withdrawn daily")):
            writer.request("POST", path, {"comment": body})
        exchange(*peers)
        exchange(*peers)
        for row in notes(writer):
            if "Withdrawn" in row["comment"]:
                writer.request("DELETE", f'{path}/{row["id"]}')
        visible(writer)
        writer.request("PATCH", f"/tasks/{child(writer)}", {"title": "Pending rename"})
        leaf = writer.task("Added concurrently", child(writer))
        writer.request("POST", f"/tasks/{leaf}/comments", {"comment": progress(writer.name, "Leaf report")})
        owner.request("DELETE", f"/tasks/{child(owner)}", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        owner.sync()
        for _ in range(2):
            writer.sync()
            writer.request("GET", f"/tasks/{leaf}", status=404)
            published = read_json(next((owner.folder / "actors").glob(f'*/{writer.state["device_id"]}.json')))
            check(all(row["node_id"] == "root" for row in published["tasks"]), "published hidden branch")
            deletes = published.get("suspended_deletes", {}).get("child", [])
            check(len(deletes) == 2 and all(c["deleted"] and not c["body"] for c in deletes),
                  "the branch did not retain exactly the two bodyless deletion events")
        writer.stop()
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(owner, observer)
        for peer in (owner, observer):
            visible(peer)
        writer.start()
        exchange(writer, owner, observer)
        exchange(*peers)
        for peer in peers:
            visible(peer)
            check(peer.request("GET", f"/tasks/{child(peer)}")["title"] == "Pending rename",
                  f"{peer.name}: restore dropped a pending edit")
            nodes = peer.state["bindings"][0]["node_tasks"]
            leaf_node, = set(nodes) - {"root", "child"}
            task = peer.request("GET", f"/tasks/{nodes[leaf_node]}")
            check(task["title"] == "Added concurrently", f"{peer.name}: lost pending child")
            comments = peer.request("GET", f"/tasks/{nodes[leaf_node]}/comments")["items"]
            check(len(comments) == 1 and "Leaf report" in comments[0]["comment"], "lost child report")


def test_same_poll_subtree_comment_removal(server):
    """Only the comment removed before the task was deleted should stay gone."""
    with clients(server, "bob") as peers:
        owner, writer = peers

        def child(peer):
            return peer.state["bindings"][0]["node_tasks"]["child"]

        def notes(peer):
            return peer.request("GET", f"/tasks/{child(peer)}/comments")["items"]

        path = f"/tasks/{child(owner)}/comments"
        owner.request("POST", path, {"comment": progress(owner.name, "Discard this report")})
        writer.request("POST", f"/tasks/{child(writer)}/comments", {"comment": "<p>Keep this note</p>"})
        exchange(*peers)
        exchange(*peers)
        removed, = [row for row in notes(owner) if "Discard" in row["comment"]]
        owner.request("DELETE", f'{path}/{removed["id"]}')
        for _ in range(2):
            owner.request("DELETE", f"/tasks/{child(owner)}", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            owner.sync()
            owner.sync()
            owner.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)
            for peer in peers:
                kept, = notes(peer)
                check("Keep this note" in kept["comment"], f"{peer.name}: restored wrong note")


def test_same_account_copied_data(server):
    verify_account_copy(server, legacy=False)


def test_same_account_legacy_copy(server):
    verify_account_copy(server, legacy=True)


def verify_account_copy(server, *, legacy):
    """Using a restored data folder on a second PC must not overwrite the first PC's edits."""
    with clients(server, "bob") as (owner, first):
        owner.post(checklist(item("x", "Entry-X", "Note-X"), item("y", "Entry-Y")))
        owner.sync()
        first.sync()
        first.sync()
        first.stop()
        second = Peer(server, first.root / "second-device", first.name)
        try:
            # Model a full copy of stopped local data, including the last
            # committed SQLite checkpoint and the publisher ID stored in JSON.
            with closing(sqlite3.connect(first.database.as_uri() + "?mode=ro", uri=True)) as source:
                with closing(sqlite3.connect(second.database)) as destination:
                    source.backup(destination)
            for path in first.data.rglob("*.json"):
                copied = second.data / path.relative_to(first.data)
                copied.parent.mkdir(parents=True, exist_ok=True)
                copied.write_bytes(path.read_bytes())
            config = first.config.read_text(encoding="utf-8")
            config = config.replace(f":{first.port}", f":{second.port}")
            config = config.replace(first.data.as_posix(), second.data.as_posix())
            second.config.write_text(config, encoding="utf-8")
            second.token, second.project, second.task_id = first.token, first.project, first.task_id
            check(first.state["device_id"] == second.state["device_id"], "copy lost publisher ID")
            if legacy:
                # Older releases only recorded the generation digest in both stores.
                for peer in (first, second):
                    for path in (peer.data / "team-sync-recovery").glob("*.json"):
                        journal = read_json(path)
                        del journal["published_hash"]
                        write_json(path, journal)
            first.start()
            second.start()
            peers = (owner, first, second)
            change_task(first, title="First title")
            change_task(second, description="<p>Second description</p>")
            first.replace_list("Entry-X", "First entry")
            second.replace_list("Note-X", "Second note")
            first.post(progress(first.name, "Report from PC1"))
            second.post(progress(second.name, "Report from PC2"))
            pending_child = second.task("New child after restore", second.task_id)
            first.sync()
            with (second.data / "team-sync.json").open("rb"):
                second.request("POST", SYNC, status=500)
            second.stop()
            second.start()
            second.sync()
            owner.sync()

            def check_reports(peer):
                rows = peer.history()
                for label in ("Report from PC1", "Report from PC2"):
                    check(sum(label in row for row in rows) == 1, f"{peer.name}: lost or duplicated {label}")
                check_task(peer, title="First title", description="<p>Second description</p>")
                html = peer.current_list()["comment"]
                check("First entry" in html and "Second note" in html, f"{peer.name}: lost item edit")

            check_reports(owner)
            check(pending_child in second.state["bindings"][0]["node_tasks"].values(), "lost pending child")
            check(len(owner.state["bindings"][0]["node_tasks"]) == 3, "missing or duplicated child on retry")
            first.stop()
            second.stop()
            second.start()
            first.start()
            second.import_from(owner)
            exchange(*peers)
            for peer in peers:
                check_reports(peer)
                check(len(peer.state["bindings"][0]["node_tasks"]) == 3, "duplicate after reimport")
            snapshots = owner.folder / "actors" / first.name
            files = {p.name for p in snapshots.glob("*.json")}
            check(len(files) == 2, "the two writers still overwrite the same publication")
            change_task(first, title="PC1 title")
            change_task(second, title="PC2 title")
            first.sync()
            conflict = expect_title_conflict(second, "PC1 title", "PC2 title")
            for peer in (owner, first):
                other = expect_title_conflict(peer, "PC1 title", "PC2 title")
                check(conflict["id"] == other["id"], "different conflicts for the same writes")
            resolve_choice(second, conflict, "PC1 title")
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="PC1 title")
            check(files == {p.name for p in snapshots.glob("*.json")}, "unstable publisher ID")
        finally:
            second.stop()


def test_disconnect(server):
    with clients(server, "bob", "readonly") as peers:
        owner, member, reader = peers
        member.post(checklist(item("x", "issue-x"), item("y", "issue-y")))
        exchange(*peers)
        reader.post(progress(reader.name, "blocked"), status=403)
        reader.request("PATCH", f"/tasks/{reader.task_id}", {"title": "blocked"}, status=403)
        reader.replace_list("issue-x", "blocked", status=403)

        # The member saved changes locally but has not published them yet.
        member.replace_list("issue-x", "queued-item")
        member.post(progress(member.name, "queued-report"))
        missing = owner.folder.with_name("disconnected")
        owner.folder.rename(missing)
        try:
            member.sync(offline=True)
            member.stop()
            member.start()
            check("queued-item" in member.current_list()["comment"], "lost unsent change on restart")
            owner.replace_list("issue-y", "offline-item")
            owner.post(progress(owner.name, "offline-report"))
            denied = member.replace_list("queued-item", "blocked", status=503)
            check(denied["code"] == 5033, "expected unavailable permission manifest")
            for peer in (member, reader):
                denied = peer.post(progress(peer.name, "blocked"), status=503)
                check(denied["code"] == 5033, "wrong offline progress error")
        finally:
            missing.rename(owner.folder)
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            check("offline-item" in html and "queued-item" in html, f"{peer.name}: lost offline edits")
            history = peer.history()
            check(not any("blocked" in text for text in history), f"{peer.name}: forbidden data synced")
            check(peer.request("GET", f"/tasks/{peer.task_id}")["title"] == "Shared", "title changed")
            for report in ("offline-report", "queued-report"):
                check(sum(report in c for c in history) == 1, f"{peer.name}: lost or duplicated {report}")


def change_access(owner, member, target, writable, *, readable=True):
    path = owner.folder / "manifest.json"
    manifest = read_json(path)
    permissions = manifest["permissions"][target]
    row, = [entry for entry in permissions if entry["username"] == member.name]
    row.update(read=readable, write=writable, assignee=False)
    write_json(path, manifest)


def test_same_account_discussions(server):
    """Two copies of one account must not overwrite comments with matching local IDs."""
    with clients(server, "bob") as (owner, first):
        second = Peer(server, first.root / "second-device", first.name)
        try:
            second.start()
            second.project = second.request("POST", "/projects", {"title": "Second device"})["id"]
            second.import_from(owner)
            second.sync()
            check(second.state["device_id"] != first.state["device_id"], "test needs two device IDs")
            peers = (owner, first, second)
            # Aim for the same database second. The immediate identity checks
            # below do not depend on the scheduler or clock granularity.
            time.sleep(1.05 - time.time() % 1)
            with ThreadPoolExecutor(max_workers=2) as pool:
                a = pool.submit(first.post, "<p>First computer</p>")
                b = pool.submit(second.post, "<p>Second computer</p>")
                left, right = a.result(), b.result()
            check(left["id"] == right["id"], "local row IDs must match")
            marker = re.compile(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->")

            def identity(body):
                encoded, = marker.findall(body)
                value = json.loads(base64.urlsafe_b64decode(encoded + "==="))
                check(value["author"] == first.name, "wrong discussion author")
                return value["id"]

            first_id, second_id = identity(left["comment"]), identity(right["comment"])
            check(first_id != second_id, "two devices produced one discussion identity")
            exchange(*peers)
            row, = [r for r in owner.rows() if "First computer" in r["comment"]]
            # An older editor strips the hidden marker. Replay with the old
            # digest as if the first HTTP response had been lost.
            for _ in range(2):
                owner.request(
                    "PUT", f'{owner.comments}/{row["id"]}', {"comment": "<p>Owner update</p>"},
                    previous=row["comment"],
                )
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    history = peer.history()
                    check(len(history) == 2, "discussion lost or duplicated")
                    by_id = {identity(body): marker.sub("", body) for body in history}
                    check(by_id == {first_id: "<p>Owner update</p>", second_id: "<p>Second computer</p>"},
                          "wrong discussion after owner update")
        finally:
            second.stop()


def test_offline_comment_revert(server):
    """A temporary edit reverted before sync must not overrule a newer remote change."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers

        def edit(peer, index, text):
            row, = [r for r in peer.rows() if index in r["comment"]]
            peer.request("PUT", f'{peer.comments}/{row["id"]}', {"comment": f"<p>{index} {text}</p>"},
                         previous=row["comment"])

        writer.post("<p>ONE original</p>")
        writer.post("<p>TWO original</p>")
        exchange(*peers)
        edit(owner, "ONE", "newer")
        row, = [r for r in owner.rows() if "TWO" in r["comment"]]
        owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"])
        owner.sync()
        # Advance past both the SQLite second and the monotonic event time.
        time.sleep(2.1)
        for index in ("ONE", "TWO"):
            edit(writer, index, "temporary")
            edit(writer, index, "original")
        writer.sync()
        exchange(writer, reader, owner)
        for peer in peers:
            text, = peer.history()
            check("ONE newer" in text, f"{peer.name}: local no-op reversed a remote edit")


def test_concurrent_discussion_edits(server):
    """Author and owner modify one discussion before either receives the other edit."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers

        def edit(peer, text):
            row, = peer.rows()
            peer.request("PUT", f'{peer.comments}/{row["id"]}', {"comment": text}, previous=row["comment"])

        def read(peer):
            row, = peer.rows()
            return row["comment"].split("<!--tasktrace-team:", 1)[0]

        writer.post("<p>Old first</p><p>Old second</p>")
        exchange(*peers)
        edit(owner, "<p>New first</p><p>Old second</p>")
        edit(writer, "<p>Old first</p><p>New second</p>")
        writer.stop()
        writer.start()
        exchange(owner, writer)
        exchange(*peers)
        for peer in peers:
            check(read(peer) == "<p>New first</p><p>New second</p>", "lost an independent paragraph")

        edit(owner, "<p>Owner edit</p>")
        edit(writer, "<p>Writer edit</p>")
        writer.sync()
        owner.sync()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                body = read(peer)
                check(body == read(reader) and body.count("Owner edit") == body.count("Writer edit") == 1,
                      f"{peer.name}: overlapping edit lost or duplicated")
        edit(writer, "<p>Reviewed</p>")
        exchange(*peers)
        for peer in peers:
            check(read(peer) == "<p>Reviewed</p>", "stale discussion came back")

        # A late deletion still applies to the single original discussion.
        row, = owner.rows()
        owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"], undo=True)
        undo_id = owner.request("GET", "/tasktrace/undo")["id"]
        edit(writer, "<p>Still offline</p>")
        exchange(*peers)
        for peer in peers:
            check(not peer.rows(), "concurrent offline edit undid a deletion")
        owner.request("POST", "/tasktrace/undo", {"id": undo_id})
        exchange(*peers)
        for peer in peers:
            check(read(peer) == "<p>Reviewed</p>", "intentional undo did not restore the discussion")


def test_concurrent_first_daily_revisions(server):
    """Two offline devices start the same author's day with no prior comment."""
    with clients(server, "bob") as (owner, first):
        second = Peer(server, first.root / "second-device", first.name)
        try:
            second.start()
            second.project = second.request("POST", "/projects", {"title": "Second device"})["id"]
            second.import_from(owner)
            second.sync()
            check(second.state["device_id"] != first.state["device_id"], "test needs two device IDs")
            peers = (owner, first, second)

            def save(peer, key, text, parents="", previous="", status=201, undo=False):
                meta = {"id": key, "author": first.name}
                marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
                attr = f' data-tasktrace-team-merged="{parents}"' if parents else ""
                body = f'<h3{attr}>每日进展 · 2026-12-16</h3><p>{text}</p><!--tasktrace-team:{marker}-->'
                return peer.request("POST", peer.comments, {"comment": body},
                                    previous=previous, status=status, undo=undo)

            def markdown(peer):
                return peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]

            def check_both():
                for peer in peers:
                    result = markdown(peer)
                    check(len(peer.rows()) == 2 and result.count("A-FIRST") == result.count("Z-FIRST") == 1,
                          f"{peer.name}: missing or duplicated a first contribution")

            with ThreadPoolExecutor(max_workers=2) as pool:
                a = pool.submit(save, first, "aaa", "A-FIRST")
                b = pool.submit(save, second, "zzz", "Z-FIRST")
                left, right = a.result(), b.result()
            check(left["id"] == save(first, "aaa", "A-FIRST")["id"], "first save retry duplicated a row")
            check(right["id"] == save(second, "zzz", "Z-FIRST")["id"], "second save retry duplicated a row")
            exchange(*peers)
            check_both()

            heads = [(row, "aaa" if "A-FIRST" in row["comment"] else "zzz") for row in first.rows()]
            primary, key = max(heads, key=lambda pair: (datetime.fromisoformat(
                pair[0]["created"].replace("Z", "+00:00")).timestamp(), pair[1]))
            save(first, "stale", "STALE", key, primary["comment"], 409)
            save(first, "both", "REVIEWED", "aaa,zzz", primary["comment"], undo=True)
            step = first.request("GET", "/tasktrace/undo")["id"]
            exchange(*peers)
            for peer in peers:
                result = markdown(peer)
                check(result.count("REVIEWED") == 1 and "A-FIRST" not in result and "Z-FIRST" not in result,
                      f"{peer.name}: reviewed day still displays old revisions")
            first.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)
            check_both()
        finally:
            second.stop()


def test_item_edit_before_receiving_resolution(server):
    """Only edits made since a reviewed local row should compete with a decision."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("one", "Original", "Old note"), item("keep", "Unrelated")))
        exchange(*peers)

        def decide(original, left, right):
            owner.replace_list(original, left)
            writer.replace_list(original, right)
            owner.sync()
            writer.sync(conflicts=1)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            choice, = [opt["value"] for opt in conflict["options"] if left in opt["value"]]
            resolve_choice(reviewer, conflict, choice)

        decide("Original", "Title A", "Title B")
        # Bob's last publication proposed Title B. He has not yet read the
        # decision about that title and makes two edits only to the note.
        writer.replace_list("Old note", "Intermediate")
        writer.replace_list("Intermediate", "New note")
        writer.sync()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check("Title A" in html and "Title B" not in html and "New note" in html,
                      f"{peer.name}: stale title returned or the independent note disappeared")

        decide("Title A", "Title C", "Title D")
        # Deliberately reverting to the pre-conflict title is a real new
        # change even though it matches the stale local merge baseline.
        writer.replace_list("Title D", "Title A")
        conflict, = writer.sync(conflicts=1)["conflicts"]
        choices = [opt["value"] for opt in conflict["options"]]
        check(len(choices) == 2 and all(any(title in value for value in choices)
                                      for title in ("Title C", "Title A")),
              "a fresh title reversal was silently replaced by the old decision")
        resolve_choice(writer, conflict, next(value for value in choices if "Title C" in value))
        exchange(*peers)

        decide("Title C", "Title E", "Title F")
        remove_item(writer, "one")
        conflict, = writer.sync(conflicts=1)["conflicts"]
        values = [opt["value"] for opt in conflict["options"]]
        check("" in values and any("Title E" in value for value in values),
              "an explicit deletion or the competing edit disappeared")
        resolve_choice(writer, conflict, "")
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check('data-id="one"' not in html and "Unrelated" in html,
                      f"{peer.name}: deleted item returned or unrelated item lost")


def test_item_multiple_decisions_while_offline(server):
    """A rejected edit must not return after two decisions; a new equal edit must survive."""
    with clients(server, "bob", "carol", "dave") as peers:
        owner, offline, reviewer, other = peers
        owner.post(checklist(item("one", "Original", "Old note")))
        exchange(*peers)
        owner.replace_list("Original", "First winner")
        offline.replace_list("Original", "First rejected")
        owner.sync()
        offline.sync(conflicts=1)
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        choice, = [opt["value"] for opt in conflict["options"] if "First winner" in opt["value"]]
        resolve_choice(reviewer, conflict, choice)
        exchange(owner, reviewer)

        owner.replace_list("First winner", "Second rejected")
        reviewer.replace_list("First winner", "Second winner")
        owner.sync()
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        choice, = [opt["value"] for opt in conflict["options"] if "Second winner" in opt["value"]]
        resolve_choice(reviewer, conflict, choice)
        exchange(owner, reviewer)

        # Bob has never read either decision and made no further edit.
        offline.sync()
        exchange(offline, owner, reviewer)
        for peer in (offline, owner, reviewer):
            check("Second winner" in peer.current_list()["comment"],
                  f"{peer.name}: rejected proposal returned after two decisions")

        # Dave had not even proposed an edit. The same text as a rejected
        # choice on Alice's computer is a new, independent proposal here.
        other.replace_list("Original", "Second rejected")
        conflict, = other.sync(conflicts=1)["conflicts"]
        values = [opt["value"] for opt in conflict["options"]]
        check(len(values) == 2 and all(any(text in value for value in values)
                                      for text in ("Second rejected", "Second winner")),
              "a new edit by another member was suppressed by an old receipt")
        resolve_choice(other, conflict, next(value for value in values if "Second rejected" in value))
        exchange(*peers)
        for peer in peers:
            check("Second rejected" in peer.current_list()["comment"],
                  f"{peer.name}: latest choice was rolled back")


def test_reattached_image(server):
    """A stale attachment ID must not replace the user's newly uploaded image."""
    image = pixel((60, 30, 250))
    different = pixel((45, 10, 180))
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        first = writer.upload(image)
        writer.post(checklist(item("x", "Headline", "Original image " + first)))
        writer.post(progress(writer.name, "Saved progress " + first))
        exchange(*peers)
        old_url = writer.check_image(writer.current_list()["comment"], image)
        writer.request("DELETE", old_url)
        current = writer.upload(image)
        current_url = writer.check_image(current, image)
        check(old_url != current_url, "test requires a replacement ID")
        old = re.search(r"Original image <img[^>]*>", writer.current_list()["comment"])
        writer.replace_list(old.group(0), "New image " + current)
        reviewer.post(progress(reviewer.name, "Other image " + reviewer.upload(different)))
        missing = owner.folder.with_name("temporarily-offline")
        owner.folder.rename(missing)
        try:
            writer.sync(offline=True)
            writer.stop()
            writer.start()
        finally:
            missing.rename(owner.folder)
        exchange(writer, reviewer, owner)
        for peer in peers:
            note = peer.current_list()["comment"]
            check("New image" in note, f"{peer.name}: lost note change")
            local = peer.check_image(note, image)
            if peer is writer:
                check(local == current_url, "replaced an existing local image")
            attachments = peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]
            check(len(attachments) == 2, f"{peer.name}: duplicated the same image")
            for label, expected in (("Saved progress", image), ("Other image", different)):
                report, = [html for html in peer.history() if label in html]
                peer.check_image(report, expected)


def test_referenced_again(server):
    """Only a new active reference should recover a deleted local file."""
    pic, other = pixel((60, 30, 250)), pixel((45, 10, 180))
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        image = owner.upload(pic)
        owner.upload(other)
        exchange(*peers)
        files = writer.request("GET", f"/tasks/{writer.task_id}")["attachments"]
        check(len(files) == 2, "expected two distinct images")
        for row in files:
            writer.request("DELETE", f'/tasks/{writer.task_id}/attachments/{row["id"]}')
        owner.post(progress(owner.name, "Reused image " + image))
        owner.sync()
        writer.sync()
        exchange(*peers)
        for peer in peers:
            report, = [html for html in peer.history() if "Reused image" in html]
            peer.check_image(report, pic)
        check(len(writer.request("GET", f"/tasks/{writer.task_id}")["attachments"]) == 1,
              "revived an unreferenced attachment")


def test_shared_progress_references(server):
    """A progress quote must follow stable shared revisions, never another device's local IDs."""
    with clients(server, "bob", "carol") as peers:
        owner, editor, reader = peers
        image = pixel((71, 103, 92))
        for peer in (editor, reader):
            # Comment 1 and attachment 1 already belong to unrelated local content.
            peer.post(progress(peer.name, "Unrelated " + peer.name))
            peer.task_id = peer.task("Private image")
            peer.upload(pixel((31, 10, 19)))
            peer.task_id = node_id(peer, "root")
        reader.post("<p>Another local entry</p>")
        photo = owner.upload(image)

        def save(peer, key, date, text, parent="", previous=""):
            meta = dict(id=key, author=owner.name, editor=peer.name)
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parent}">每日进展 · {date}</h3>'
            peer.request("POST", peer.comments, {"comment": heading + text + f"<!--tasktrace-team:{tag}-->"},
                         previous=previous, status=201)

        def find(peer, label):
            row, = [row for row in peer.rows() if f"</h3><p>{label}</p>" in row["comment"]]
            return row

        day = "2026-12-12"
        save(owner, "old", day, "<p>Original</p>")
        old = find(owner, "Original")
        save(owner, "new", day, f"<p>Corrected</p><p>{photo}</p>", "old", old["comment"])
        latest = find(owner, "Corrected")
        check(old["id"] == find(editor, "Unrelated bob")["id"], "fixture requires colliding comment IDs")
        quote = (f'<blockquote data-tasktrace-reference="1" data-reference-id="r{"e" * 32}" '
                 f'data-task-id="{owner.task_id}" data-date="{day}" data-comment-ids="{old["id"]},{latest["id"]}">'
                 f'<p><strong>引用 {day} 的进展</strong> <a href="/tasks/{owner.task_id}#comment-{latest["id"]}">'
                 f'查看原记录</a></p><div data-tasktrace-reference-content="1"><p>Corrected</p><p>{photo}</p></div></blockquote>')
        save(owner, "quote", "2026-12-13", "<p>Review</p>" + quote)
        exchange(*peers)

        def verify(peer, label):
            ids = sorted(find(peer, key)["id"] for key in ("Original", "Corrected"))
            row = find(peer, label)
            body = row["comment"]
            attrs = (f'data-task-id="{peer.task_id}"', f'data-comment-ids="{ids[0]},{ids[1]}"',
                     f'href="/tasks/{peer.task_id}#comment-{ids[-1]}"')
            check(all(attr in body for attr in attrs), f"{peer.name}: expected {attrs} in {body}")
            check(body.count('data-tasktrace-reference="1"') == 1 and body.count("Corrected") == 1,
                  f"{peer.name}: missing or duplicated snapshot")
            peer.check_image(body, image)
            file, = peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]
            check(peer.request("GET", f'/tasks/{peer.task_id}/attachments/{file["id"]}') == image,
                  f"{peer.name}: imported an unrelated attachment")
            return body

        for peer in peers:
            verify(peer, "Review")
        prior = verify(editor, "Review")
        snapshot, = re.findall(r"<blockquote .*?</blockquote>", prior, re.S)
        save(editor, "again", "2026-12-13", "<p>Follow-up</p>" + snapshot, "quote", prior)
        exchange(editor, reader, owner)
        before = [{r["id"]: (r["comment"], r["updated"]) for r in peer.rows()} for peer in peers]
        for peer in peers:
            peer.stop()
            peer.start()
        exchange(*reversed(peers))
        exchange(*peers)
        for peer, saved in zip(peers, before):
            verify(peer, "Review")
            verify(peer, "Follow-up")
            check(saved == {r["id"]: (r["comment"], r["updated"]) for r in peer.rows()},
                  f"{peer.name}: repeated reference translation changed a comment")


def test_shared_progress_deleted_reference(server):
    """A peer first connecting after deletion must retain the quote without linking to a decoy."""
    with clients(server, "bob", "carol") as peers:
        owner, early, late = peers
        png = pixel((10, 175, 80))
        for peer in (early, late):
            peer.post(progress(peer.name, "Unrelated local record"))
        picture = owner.upload(png)
        owner.post(progress(owner.name, "Source photo" + picture))
        source, = owner.rows()
        key = source["id"]
        check(late.rows()[0]["id"] == key, "fixture must reuse the source ID")
        ref = (f'<blockquote data-tasktrace-reference="1" data-reference-id="r{"f" * 32}" '
               f'data-task-id="{owner.task_id}" data-date="2026-12-10" data-comment-ids="{key}">'
               f'<p><strong>引用 2026-12-10 的进展</strong> <a href="/tasks/{owner.task_id}#comment-{key}">'
               f'查看原记录</a></p><div data-tasktrace-reference-content="1"><p>Source photo</p><p>{picture}</p></div></blockquote>')
        current = progress(owner.name, "Follow-up").replace("2026-12-10", "2026-12-11")
        owner.post(current.replace("<!--tasktrace-team:", ref + "<!--tasktrace-team:"))
        owner.sync()
        early.sync()
        owner.request("DELETE", f'{owner.comments}/{key}', previous=source["comment"], undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        owner.sync()
        late.sync()
        exchange(*peers)
        late.stop()
        late.start()
        exchange(*reversed(peers))
        for peer in peers:
            rows = peer.rows()
            row, = [row for row in rows if "Follow-up" in row["comment"]]
            body = row["comment"]
            check(not any("</h3><p>Source photo" in r["comment"] for r in rows), "deleted source resurrected")
            check(body.count("Source photo") == 1, "quoted text lost after deletion")
            peer.check_image(body, png)
            md = peer.request("GET", f"/tasks/{peer.task_id}/markdown")
            check(not md["warnings"] and md["markdown"].count(base64.b64encode(png).decode()) == 1,
                  "export no longer contains the frozen image")
            check('data-tasktrace-source-missing="1"' in body and 'data-comment-ids=""' in body,
                  f"{peer.name}: missing source was not marked")
            if peer is late:
                live = {r["id"] for r in rows}
                ids = {int(i) for values in re.findall('data-comment-ids="([0-9,]+)"', body) for i in values.split(",")}
                check(not live.intersection(ids), "the reference points to unrelated local comments")
                check(not re.search(r'href="/tasks/\d+#comment-\d+"', body), "missing source still has a clickable link")

        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        exchange(*reversed(peers))
        for peer in peers:
            rows = peer.rows()
            restored, = [r for r in rows if "</h3><p>Source photo" in r["comment"]]
            follow, = [r for r in rows if "Follow-up" in r["comment"]]
            link = f'/tasks/{peer.task_id}#comment-{restored["id"]}'
            check(f'href="{link}"' in follow["comment"] and 'data-tasktrace-source-missing' not in follow["comment"],
                  f"{peer.name}: undo did not restore the local reference")
            peer.check_image(follow["comment"], png)


def test_progress_multiple_removed_bases(server):
    """Two offline contributors started from different subsequently removed versions."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, editor = peers

        def find(peer, key):
            row, = [r for r in peer.rows() if f"<p>{key}</p>" in r["comment"]]
            return row["comment"]

        def post(peer, day, key, parents="", previous="", status=201):
            meta = {"id": key, "author": writer.name, "editor": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            attr = f' data-tasktrace-team-merged="{parents}"' if parents else ""
            html = f"<h3{attr}>每日进展 · 2026-12-{day}</h3><p>{key}</p><!--tasktrace-team:{tag}-->"
            before = find(peer, previous) if previous else previous
            peer.request("POST", peer.comments, {"comment": html}, previous=before, status=status)

        def remove(key):
            row, = [r for r in owner.rows() if f"<p>{key}</p>" in r["comment"]]
            owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"])

        def verify(expected):
            for peer in peers:
                text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
                visible = sorted(re.findall(r"rev-[a-z]+-\d+", text))
                check(visible == sorted(expected), f"{peer.name}: missing or stale contribution {visible}")
                rows = peer.rows()
                archived = sorted(re.search(r"<p>(rev-[a-z]+-\d+)</p>", row["comment"])[1]
                                  for row in rows if row.get("progress_archived"))
                check(archived == ["rev-base-12", "rev-left-12", "rev-right-12"],
                      f"{peer.name}: missing or incorrectly archived history {archived}")

        # Older saves do not carry an empty-day origin. Carol now goes offline.
        for day in (10, 11, 12):
            post(writer, day, f"rev-base-{day}", previous=None)
        exchange(*peers)
        for day in (10, 11):
            remove(f"rev-base-{day}")
            post(owner, day, f"rev-next-{day}", previous=None)
        post(owner, 12, "rev-left-12", "rev-base-12", "rev-base-12")
        post(writer, 12, "rev-right-12", "rev-base-12", "rev-base-12")
        exchange(owner, writer)
        post(owner, 12, "rev-merged-12", "rev-base-12,rev-left-12,rev-right-12", "rev-right-12")
        exchange(owner, writer)

        # Bob also disconnects. Alice removes both versions and starts fresh on two days.
        for key in ("rev-next-10", "rev-next-11", "rev-merged-12"):
            remove(key)
        for day in (11, 12):
            post(owner, day, f"rev-fresh-{day}")
        owner.sync()
        for day in (10, 11):
            post(writer, day, f"rev-writer-{day}", f"rev-next-{day}", f"rev-next-{day}")
        for day in (10, 11, 12):
            post(editor, day, f"rev-zeditor-{day}", f"rev-base-{day}", f"rev-base-{day}")
        writer.sync()
        editor.sync()
        active = {
            10: ["rev-writer-10", "rev-zeditor-10"],
            11: ["rev-fresh-11", "rev-writer-11", "rev-zeditor-11"],
            12: ["rev-fresh-12", "rev-zeditor-12"],
        }
        for order in (peers, tuple(reversed(peers))):
            exchange(*order)
            verify([key for heads in active.values() for key in heads])
            editor.stop()
            editor.start()

        for day, heads in active.items():
            primary = heads[-1]
            incomplete = ",".join(key for key in heads if not key.startswith("rev-writer-") and key != "rev-fresh-12")
            post(owner, day, f"rev-stale-{day}", incomplete, primary, 409)
            post(writer, day, f"rev-complete-{day}", ",".join(heads), primary)
        post(editor, 11, "rev-other-11", ",".join(active[11]), "rev-zeditor-11")
        exchange(*reversed(peers))
        verify(["rev-complete-10", "rev-complete-11", "rev-other-11", "rev-complete-12"])
        post(owner, 11, "rev-incomplete-11", "rev-other-11", "rev-other-11", 409)
        post(owner, 11, "rev-final-11", "rev-complete-11,rev-other-11", "rev-other-11")
        for order in (peers, tuple(reversed(peers))):
            exchange(*order)
            verify(["rev-complete-10", "rev-final-11", "rev-complete-12"])


def test_repeated_daily_edits(server):
    """A second simultaneous edit starts from what both readers actually saw last time."""
    with clients(server, "bob", "carol", "dave") as peers:
        owner, writer, reviewer, observer = peers

        def key(row):
            tag = re.search(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->", row["comment"])[1]
            return json.loads(base64.urlsafe_b64decode(tag + "==="))["id"]

        def post(peer, label, words, parents=(), status=201):
            rows = [row for row in peer.rows() if key(row) in parents]

            def order(row):
                return datetime.fromisoformat(row["created"].replace("Z", "+00:00")).timestamp(), key(row)

            previous = max(rows, key=order)["comment"] if rows else ""
            meta = {"id": label, "author": writer.name, "editor": peer.name}
            marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{",".join(parents)}">每日进展 · 2026-12-16</h3>'
            content = "".join(f"<p>{word}</p>" for word in words)
            body = f"{heading}{content}<!--tasktrace-team:{marker}-->"
            return peer.request("POST", peer.comments, {"comment": body}, previous=previous, status=status)

        version = ["ALPHA0", "BRAVO0", "CHARLIE0"]
        post(writer, "original", version)
        exchange(*peers)
        parents = ["original"]
        for number in range(1, 4):
            jobs = []
            updated = []
            for column, peer in enumerate((owner, writer, reviewer)):
                words = version.copy()
                words[column] = version[column][:-1] + str(number)
                updated.append(words[column])
                jobs.append((peer, f"round-{number}-{column}", words))
            with ThreadPoolExecutor(max_workers=3) as pool:
                writes = [pool.submit(post, peer, label, words, parents) for peer, label, words in jobs]
                for future in writes:
                    future.result()
            for peer in peers[number:] + peers[:number]:
                peer.sync()
            exchange(*reversed(peers))
            observer.stop()
            observer.start()
            exchange(*peers)
            version = updated
            for peer in peers:
                text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
                display = re.findall(r"(?:ALPHA|BRAVO|CHARLIE)\d+", text)
                check(display == version, f"{peer.name}: round {number} duplicated previous edits {display}")
                check(len(peer.rows()) == 1 + 3 * number, f"{peer.name}: history changed in round {number}")
            parents = [job[1] for job in jobs]
        post(reviewer, "reviewed", ["FINAL"], parents)
        exchange(*peers)
        for peer in peers:
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(text.count("FINAL") == 1 and "ALPHA" not in text and "BRAVO" not in text and "CHARLIE" not in text,
                  f"{peer.name}: a previous edit returned after review")


def test_concurrent_daily_revisions(server):
    """Both editors started from one shared daily update before seeing each other."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def revision(peer, revision_id, parents, text, previous, status=201):
            meta = {"id": revision_id, "author": writer.name, "editor": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parents}">每日进展 · 2026-12-15</h3>'
            html = f"{heading}<p>{text}</p><!--tasktrace-team:{tag}-->"
            return peer.request("POST", peer.comments, {"comment": html}, previous=previous, status=status)

        def read(peer, text):
            row, = [row for row in peer.rows() if f"<p>{text}</p>" in row["comment"]]
            return row

        revision(writer, "start", "", "Original", "")
        exchange(*peers)
        revision(owner, "v-B", "start", "Edit B", read(owner, "Original")["comment"])
        revision(writer, "v-A", "start", "Edit A", read(writer, "Original")["comment"])
        exchange(*peers)
        for peer in peers:
            heads = [(read(peer, f"Edit {label}"), "v-" + label) for label in ("A", "B")]
            primary, key = max(heads, key=lambda pair: (datetime.fromisoformat(
                pair[0]["created"].replace("Z", "+00:00")).timestamp(), pair[1]))
            # The primary digest alone cannot prove that both contributions were read.
            revision(peer, "stale", f"start,{key}", "Missing branch", primary["comment"], 409)
        revision(reviewer, "combined", "start,v-A,v-B", "Both contributions", primary["comment"])
        exchange(*peers)
        for peer in peers:
            for text in ("Original", "Edit A", "Edit B", "Both contributions"):
                read(peer, text)
            check(not any("Missing branch" in html for html in peer.history()), "stale save committed")


def test_archived_daily_progress(server):
    """Deleting the current revision must not turn history back into today's progress."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, other = peers
        initial, latest, neighbor, fresh = "OLD-REVISION", "LATEST-REVISION", "OTHER-AUTHOR", "FRESH-REVISION"

        def submit(peer, text, parent="", previous=""):
            meta = {"id": text, "author": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            attr = f' data-tasktrace-team-merged="{parent}"' if parent else ""
            body = f"<h3{attr}>每日进展 · 2026-12-15</h3><p>{text}</p><!--tasktrace-team:{tag}-->"
            peer.request("POST", peer.comments, {"comment": body}, previous=previous, status=201)

        def find(rows, text):
            entry, = [row for row in rows if f"<p>{text}</p>" in row["comment"]]
            return entry

        submit(writer, initial)
        submit(other, neighbor)
        exchange(*peers)
        submit(writer, latest, initial, find(writer.rows(), initial)["comment"])
        exchange(*peers)
        originals = {p.name: find(p.rows(), initial)["comment"] for p in peers}

        def verify(peer, current, archived):
            rows = peer.rows()
            old = find(rows, initial)
            check(old["comment"] == originals[peer.name], f"{peer.name}: history was rewritten")
            check(bool(old.get("progress_archived")) == archived, f"{peer.name}: wrong history flag")
            check(not find(rows, neighbor).get("progress_archived"), f"{peer.name}: archived another author")
            if current:
                check(not find(rows, current).get("progress_archived"), f"{peer.name}: archived current revision")
            check(len(rows) == 2 + int(bool(current)), f"{peer.name}: unexpected history rows")
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            for key in (initial, latest, neighbor, fresh):
                check(text.count(key) == int(key in (neighbor, current)),
                      f"{peer.name}: wrong Markdown after revision change for {key}")

        def delete_latest(undo=False):
            row = find(owner.rows(), latest)
            owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"], undo=undo)

        for peer in peers:
            verify(peer, latest, False)
        delete_latest(undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        verify(owner, None, True)
        exchange(*peers)
        for peer in peers:
            verify(peer, None, True)

        owner.request("POST", "/tasktrace/undo", {"id": step})
        verify(owner, latest, False)
        exchange(*peers)
        for peer in peers:
            verify(peer, latest, False)

        delete_latest()
        exchange(*peers)
        for peer in peers:
            verify(peer, None, True)
        # A late retry cannot succeed by matching a historical comment.
        writer.request("POST", writer.comments, {"comment": originals[writer.name]}, previous="", status=409)
        # A guarded first save uses the digest of an empty day, not the archived body.
        submit(writer, fresh)
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                verify(peer, fresh, True)


def test_separated_daily_paragraphs(server):
    """Do not replay old text when contributors update different paragraphs of one entry."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def revise(peer, revision_id, parents, body, previous="", status=201):
            meta = {"id": revision_id, "author": writer.name, "editor": peer.name}
            marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parents}">每日进展 · 2026-12-15</h3>'
            html = f"{heading}{body}<!--tasktrace-team:{marker}-->"
            return peer.request("POST", peer.comments, {"comment": html}, previous=previous, status=status)

        base = "<p>Old-A</p><p>Same</p><p>Old-B</p><p>Old-C</p>"
        revise(writer, "initial", "", base)
        exchange(*peers)
        edges = base.replace("Old-A", "New-A").replace("Old-C", "New-C")
        middle = base.replace("Old-B", "New-B")
        for who, label, change in ((owner, "edges", edges), (writer, "middle", middle)):
            old, = who.rows()
            revise(who, label, "initial", change, old["comment"])
        exchange(*peers)
        for peer in peers:
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(text.count("Same") == 1 and "Old-" not in text and
                  all(text.count(f"New-{i}") == 1 for i in "ABC"), f"{peer.name}: obsolete paragraphs {text}")
            check(len(peer.rows()) == 3, "history overwritten while combining paragraphs")


def test_deleted_progress_replay(server):
    """A retry must not recreate a shared day after explicit removal or Undo."""
    with clients(server, "bob") as peers:
        owner, writer = peers
        initial = progress(writer.name, "Same text after deletion")
        different = initial.replace("Same text after deletion", "Changed retry")

        def post(body, status=201, previous="", undo=False, path=None):
            return writer.request("POST", path or writer.comments, {"comment": body},
                                  previous=previous, status=status, undo=undo)

        def remove(peer, undo=False):
            row, = peer.rows()
            peer.request("DELETE", f'{peer.comments}/{row["id"]}', previous=row["comment"], undo=undo)

        def undo_id(peer):
            return peer.request("GET", "/tasktrace/undo")["id"]

        post(initial)
        exchange(*peers)
        remove(owner, undo=True)
        step = undo_id(owner)
        exchange(*peers)
        writer.stop()
        writer.start()
        post(initial, 409)
        post(different, 409)
        post(initial, 409, previous=None)
        check(not writer.rows(), "an old operation recreated the removed day")

        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        restored, = writer.rows()
        check(post(initial)["id"] == restored["id"], "a live restored operation lost idempotency")
        remove(owner)
        exchange(*peers)
        child = writer.state["bindings"][0]["node_tasks"]["child"]
        post(initial, path=f"/tasks/{child}/comments")
        post(initial, 409)

        # Neither of these removals reached the shared folder.
        legacy = progress(writer.name, "Unpublished older client")
        post(legacy, previous=None)
        remove(writer)
        post(legacy, 409, previous=None)
        undone = progress(writer.name, "Unpublished save")
        post(undone, undo=True)
        writer.request("POST", "/tasktrace/undo", {"id": undo_id(writer)})
        post(undone, 409)

        # A new user action can legitimately recreate the same text.
        fresh = progress(writer.name, "Same text after deletion")
        post(fresh)
        exchange(*peers)
        for peer in peers:
            row, = peer.rows()
            check("Same text after deletion" in row["comment"], "legitimate replacement was blocked")
            child = peer.state["bindings"][0]["node_tasks"]["child"]
            result = peer.request("GET", f"/tasks/{child}/comments")
            check(len(result["items"]) == 1, "deletion identity crossed tasks")


def test_offline_progress_after_deletion(server):
    """An old row edit must respect deletion. A new contribution keeps its own identity."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def post(peer, day, key, parent="", previous="", status=201):
            meta = {"id": key, "author": writer.name, "editor": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parent}">每日进展 · 2026-12-{day}</h3>'
            body = f"{heading}<p>{key}</p><!--tasktrace-team:{tag}-->"
            return peer.request("POST", peer.comments, {"comment": body}, previous=previous, status=status)

        def find(peer, key):
            row, = [r for r in peer.rows() if f"<p>{key}</p>" in r["comment"]]
            return row

        def delete(key, undo=False):
            row = find(owner, key)
            owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"], undo=undo)

        post(writer, 10, "first-day")
        post(writer, 11, "earlier")
        exchange(*peers)
        post(writer, 11, "removed", "earlier", find(writer, "earlier")["comment"])
        exchange(*peers)

        delete("first-day")
        post(owner, 10, "fresh-day")
        delete("removed", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        owner.sync()
        # The offline device can have a later timestamp without seeing either deletion.
        time.sleep(1.2)
        post(writer, 10, "offline-day", "first-day", find(writer, "first-day")["comment"])
        row = find(writer, "removed")
        writer.request("PUT", f'{writer.comments}/{row["id"]}',
                       {"comment": row["comment"].replace("<p>removed</p>", "<p>late-edit</p>")}, previous=row["comment"])
        writer.sync()
        for cycle in range(2):
            exchange(*peers)
            exchange(*reversed(peers))
            for peer in peers:
                text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
                check(text.count("offline-day") == text.count("fresh-day") == 1,
                      f"{peer.name}: one side of a post-deletion edit vanished: {text}")
                check(not any(key in text for key in ("earlier", "late-edit", "removed", "first-day")),
                      f"{peer.name}: an old row was resurrected: {text}")
                check(len(peer.rows()) == 3 and find(peer, "earlier").get("progress_archived"),
                      f"{peer.name}: wrong archived progress after offline edit")
            if not cycle:
                writer.stop()
                writer.start()
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            find(peer, "removed")
            check(not find(peer, "earlier").get("progress_archived"), "undo did not restore history")
        primary = find(writer, "offline-day")["comment"]
        post(writer, 10, "stale", "offline-day", primary, 409)
        post(writer, 10, "accepted", "fresh-day,offline-day", primary)
        exchange(*peers)
        for peer in peers:
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(text.count("accepted") == 1 and "offline-day" not in text and "fresh-day" not in text,
                  f"{peer.name}: resolved versions returned: {text}")


def test_overlapping_daily_edits(server):
    """Concurrent edits must not restore a neighboring paragraph or duplicate the text around an image."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def revise(peer, day, key, body, parent=""):
            meta = {"id": key, "author": writer.name, "editor": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parent}">每日进展 · 2026-12-{day}</h3>'
            html = f"{heading}{body}<!--tasktrace-team:{tag}-->"
            previous = next((row["comment"] for row in peer.rows() if f"2026-12-{day}" in row["comment"]), "")
            return peer.request("POST", peer.comments, {"comment": html}, previous=previous, status=201)

        base = "<p>OLD-FIRST</p><p>OLD-MIDDLE</p><p>OLD-LAST</p>"
        spaced = "<p>OLD-START</p>\n  <p>ANCHOR</p>\r\n<p>OLD-END</p>"
        revise(writer, 12, "block", base)
        revise(writer, 13, "spaced", spaced)
        revise(writer, 14, "picture", "<p>OLD-TEXT</p>")
        exchange(*peers)
        revise(owner, 12, "block-A", base.replace("OLD-FIRST", "FIRST-A").replace("OLD-MIDDLE", "MIDDLE-B"), "block")
        revise(writer, 12, "block-B", base.replace("OLD-FIRST", "FIRST-B").replace("OLD-LAST", "LAST-C"), "block")
        revise(owner, 13, "space-A", spaced.replace("OLD-START", "NEW-START"), "spaced")
        revise(writer, 13, "space-B", spaced.replace("OLD-END", "NEW-END"), "spaced")
        left, right = pixel((33, 53, 110)), pixel((220, 51, 101))
        revise(owner, 14, "photo-A", "<p>" + owner.upload(left) + "OLD-TEXT</p>", "picture")
        revise(writer, 14, "photo-B", "<p>OLD-TEXT" + writer.upload(right) + "</p>", "picture")
        revise(reviewer, 14, "text-C", "<p>NEW-TEXT</p>", "picture")
        exchange(*peers)
        for cycle in range(2):
            exchange(*reversed(peers))
            for peer in peers:
                export = peer.request("GET", f"/tasks/{peer.task_id}/markdown")
                text = export["markdown"]
                check(len(peer.rows()) == 10, "source comments were removed")
                check("OLD-" not in text, f"{peer.name}: obsolete paragraph restored {re.sub('data:image[^)]+', 'PIC', text)}")
                for key in ("FIRST-A", "FIRST-B", "MIDDLE-B", "LAST-C", "NEW-START", "ANCHOR", "NEW-END", "NEW-TEXT"):
                    check(text.count(key) == 1, f"{peer.name}: expected one {key}")
                a, b = (base64.b64encode(image).decode() for image in (left, right))
                check(text.count(a) == text.count(b) == 1 and text.index(a) < text.index("NEW-TEXT") < text.index(b),
                      f"{peer.name}: missing or misplaced inline picture")
            if not cycle:
                reviewer.stop()
                reviewer.start()


def test_parallel_daily_paragraphs(server):
    """Do not replay old text when contributors update different paragraphs of one entry."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def revise(peer, revision_id, parents, body, previous="", status=201):
            meta = {"id": revision_id, "author": writer.name, "editor": peer.name}
            marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parents}">每日进展 · 2026-12-15</h3>'
            html = f"{heading}{body}<!--tasktrace-team:{marker}-->"
            return peer.request("POST", peer.comments, {"comment": html}, previous=previous, status=status)

        base = "<p>Old-A</p><p>Same</p><p>Old-B</p><p>Old-C</p>"
        revise(writer, "initial", "", base)
        exchange(*peers)
        for who, label in zip(peers, "ABC"):
            old, = who.rows()
            revise(who, f"branch-{label}", "initial", base.replace(f"Old-{label}", f"New-{label}"), old["comment"])
        exchange(*peers)
        for peer in peers:
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(text.count("Same") == 1 and "Old-" not in text and
                  all(text.count(f"New-{i}") == 1 for i in "ABC"), f"{peer.name}: obsolete paragraphs {text}")
            check(len(peer.rows()) == 4, "history overwritten while combining paragraphs")


def test_comment_access(server):
    """Imported comments belong to the actual writer despite local database IDs."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, other = peers
        owner.post("<p>Owner discussion</p>")
        writer.post("<p>Writer discussion</p>")
        writer.post(progress(other.name, "Correction by Bob", editor="ORG\\bob"))
        owner.post(checklist(item("one", "Removable")))
        exchange(*peers)

        def change(peer, text, updated=None, status=None):
            row, = [row for row in peer.rows() if text in row["comment"]]
            body = {"comment": row["comment"].replace(text, updated)} if updated else None
            peer.request(
                "PUT" if body else "DELETE", f'{peer.comments}/{row["id"]}',
                body, previous=row["comment"], status=status,
            )

        change(writer, "Owner discussion", "Overwrite", status=403)
        change(other, "Writer discussion", status=403)
        change(other, "Correction by Bob", status=403)
        change(writer, "Correction by Bob", "Revised by Bob")
        change(writer, "Writer discussion", "Written by Bob")
        # Removing the last writable checklist entry is still a shared list operation.
        last = writer.current_list()
        writer.request("DELETE", f'{writer.comments}/{last["id"]}', previous=last["comment"])
        exchange(*peers)
        change(owner, "Written by Bob", "Updated by owner")
        exchange(*peers)
        for peer in peers:
            history = peer.history()
            for text in ("Owner discussion", "Updated by owner", "Revised by Bob"):
                check(sum(text in row for row in history) == 1, f"{peer.name}: lost {text}")
            check(not any(CHECKLIST in row for row in history), "last item reappeared")
        change(owner, "Updated by owner")
        exchange(*peers)
        for peer in peers:
            check(not any("Updated by owner" in row for row in peer.history()), "owner deletion lost")


def transfer(peer, source, target, key="entry", *, status=None, confirm=False, undo=False):
    return peer.request(
        "POST", f"/tasks/{source}/outstanding/move",
        dict(item_id=key, target_task_id=target, before_item_id=""),
        status=status, confirm_share=confirm, undo=undo,
    )


def node_id(peer, node):
    return peer.state["bindings"][0]["node_tasks"][node]


def task_entries(peer, task):
    rows = peer.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
    return [entry for row in rows if CHECKLIST in row["comment"]
            for entry in re.findall(r'<li [^>]*data-id="entry"[^>]*>.*?</li>', row["comment"], re.S)]


def test_legacy_uncommitted_upload(server):
    """An old read-only peer may publish its draft even with no write grant."""
    with clients(server, "readonly", "carol") as (owner, old, writer):
        image, regular = pixel((3, 8, 51)), pixel((70, 60, 81))
        writer.upload(regular)
        writer.sync()
        digest = hashlib.sha256(image).hexdigest()
        legacy = owner.folder / "actors" / old.name / (old.state["device_id"] + ".json")
        snapshot = read_json(legacy)
        root, = [task for task in snapshot["tasks"] if task["node_id"] == "root"]
        root["attachments"] = [dict(id=digest, name="draft.png", mime="image/png", size=len(image),
                                    source_task_id=old.task_id, source_attachment_id=7)]
        root["description"] = f'<img src="/api/v1/tasks/{old.task_id}/attachments/7">'
        (owner.folder / "attachments" / digest).write_bytes(image)
        write_json(legacy, snapshot)
        owner.sync()
        writer.sync()
        owner.stop()
        owner.start()
        owner.sync()
        for peer in (owner, writer):
            task = peer.request("GET", f"/tasks/{peer.task_id}")
            file, = task["attachments"]
            check(peer.request("GET", f'/tasks/{peer.task_id}/attachments/{file["id"]}') == regular,
                  "a legacy draft displaced an authorized standalone file")
            check(not task["description"], "read-only description was imported")
            path = owner.folder / "actors" / peer.name / (peer.state["device_id"] + ".json")
            check(digest not in path.read_text(encoding="utf-8"), "uncommitted draft was republished")
        check((owner.folder / "attachments" / digest).read_bytes() == image, "deleted another peer's file")


def test_published_standalone_file(server):
    """A legitimate upload has no HTML reference when the author loses access."""
    for keep_read in (False, True):
        with clients(server, "bob", "carol") as (owner, writer, reader):
            image = pixel((77, 148, 206))
            writer.upload(image)
            writer.sync()
            owner.request("PUT", "/tasktrace/team/permissions", {
                "task_id": owner.task_id, "share_id": owner.share,
                "permissions": [{"username": writer.name, "read": False, "write": False}],
            })
            if keep_read:
                change_access(owner, writer, "root", False)
            reader.sync()
            owner.sync()
            for peer in (owner, reader):
                task = peer.request("GET", f"/tasks/{peer.task_id}")
                file, = task.get("attachments") or []
                check(peer.request("GET", f'/tasks/{peer.task_id}/attachments/{file["id"]}') == image,
                      "authorized attachment missing after permission change")


def test_move_while_deleted_and_edited(server):
    """A concurrent delete of the old location must not strand an offline edit there."""
    for delete_first in (False, True):
        with clients(server, "bob", "carol") as peers:
            mover, remover, editor = peers
            mover.post(checklist(item("entry", "Review", "Before"), item("keep", "Untouched")))
            exchange(*peers)
            transfer(mover, mover.task_id, node_id(mover, "child"))
            remove_item(remover, "entry")
            image = pixel((120, 67, 128))
            editor.replace_list("Before", "After " + editor.upload(image))
            for peer in ((remover, mover) if delete_first else (mover, remover)):
                peer.sync()
            editor.sync()
            exchange(*peers)
            for peer in peers:
                check(not task_entries(peer, peer.task_id), "obsolete source copy came back")
                check("Untouched" in peer.current_list()["comment"], "neighbor lost")
                peer.task_id = node_id(peer, "child")
                entry, = task_entries(peer, peer.task_id)
                check("After" in entry and "Before" not in entry, "lost concurrent note")
                peer.check_image(entry, image)


def test_move_undo_edited(server):
    """An unobserved edit follows a published move back, in either sync order."""
    for edit_first in (True, False):
        with clients(server, "bob", "carol") as peers:
            owner, editor, late = peers
            owner.post(checklist(item("entry", "Move", "Original"), item("keep", "Keep")))
            exchange(*peers)
            transfer(owner, owner.task_id, node_id(owner, "child"), undo=True)
            exchange(*peers)
            editor.task_id = node_id(editor, "child")
            editor.replace_list("Original", "Edited by member")
            if edit_first:
                editor.sync()
            step = owner.request("GET", "/tasktrace/undo")["id"]
            owner.request("POST", "/tasktrace/undo", {"id": step})
            owner.sync()
            exchange(editor, owner, late)
            for peer in peers:
                entry, = task_entries(peer, node_id(peer, "root"))
                check("Edited by member" in entry, "undo overwrote a concurrent edit")
                check(not task_entries(peer, node_id(peer, "child")), "undo left a duplicate")


def test_move_undo_superseded(server):
    """An old undo cannot overwrite a newer move or restore a deleted copy."""
    for mode in ("move", "delete", "remove_before_move", "remove_after_move"):
        with clients(server, "bob") as peers:
            owner, writer = peers
            owner.post(checklist(item("entry", "Move", "Original"), item("keep", "Other")))
            exchange(*peers)
            transfer(owner, owner.task_id, node_id(owner, "child"), undo=True)
            if mode.startswith("remove"):
                remove_item(writer, "entry", undo=True)
                if mode == "remove_before_move":
                    writer.sync()
                owner.sync()
                writer.sync()
                undoer, expected = writer, "child"
            else:
                owner.sync()
                writer.sync()
                writer.task_id = node_id(writer, "child")
                if mode == "delete":
                    remove_item(writer, "entry")
                    expected = None
                else:
                    transfer(writer, writer.task_id, node_id(writer, "root"))
                    expected = "root"
                writer.sync()
                undoer = owner
            step = undoer.request("GET", "/tasktrace/undo")["id"]
            undoer.request("POST", "/tasktrace/undo", {"id": step}, status=409)
            exchange(*peers)
            for peer in peers:
                for node in ("root", "child"):
                    entries = task_entries(peer, node_id(peer, node))
                    check(len(entries) == int(node == expected), f"{mode}: stale undo changed {node}")


def test_multi_hop_move_permissions(server):
    """An unsynced stop still holds the activity snapshot, note and photo."""
    for back in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, limited = peers
            image = pixel((32, 77, 23))
            owner.task("Second child", owner.task_id)
            owner.post(checklist(item("entry", "Private title", "Private note" + owner.upload(image)),
                                 item("keep", "Keep this")))
            owner.sync()
            change_access(owner, limited, "root/outstanding/entry", False, readable=False)
            exchange(*peers)
            other, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
            destination = "root" if back else other
            nodes = ("root", "child", other)

            def check_hidden():
                for node in nodes:
                    task = node_id(limited, node)
                    check(not task_entries(limited, task), "private item visible")
                    check(not limited.request("GET", f"/tasks/{task}").get("attachments"),
                          "photo exposed through a previous task")
                    rows = limited.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
                    check(not any("Private title" in r["comment"] or "Private note" in r["comment"] or
                                  'data-item-id="entry"' in r["comment"] for r in rows),
                          "private item activity exposed through an intermediate task")

            check_hidden()
            transfer(writer, writer.task_id, node_id(writer, "child"))
            transfer(writer, node_id(writer, "child"), node_id(writer, destination))
            writer.stop()
            writer.start()
            owner.replace_list("Private note", "Concurrent note")
            if not back:
                change_access(owner, writer, "child", False)
                writer.sync(pending=True)
                limited.sync()
                owner.sync()
                check_hidden()
                check(len(task_entries(owner, owner.task_id)) == 1, "source published without middle grant")
                check(not task_entries(owner, node_id(owner, other)), "target published without middle grant")
                change_access(owner, writer, "child", True)
            writer.sync()
            limited.sync()
            check_hidden()
            exchange(*peers)
            check_hidden()
            for peer in (owner, writer):
                entries = [(node, entry) for node in nodes for entry in task_entries(peer, node_id(peer, node))]
                check(len(entries) == 1 and entries[0][0] == destination, "lost or duplicated transferred item")
                check("Concurrent note" in entries[0][1], "concurrent change lost in transit")
                peer.task_id = node_id(peer, destination)
                peer.check_image(entries[0][1], image)
                peer.task_id = node_id(peer, "child")
                actions = [row for row in peer.history() if 'data-item-id="entry"' in row]
                check(len(actions) == 2, "intermediate history lost or duplicated for authorized member")


def test_move_delete_before_sync(server):
    """A moved-and-removed item must not publish a readable history on the target."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, limited = peers
        image = pixel((40, 50, 60))
        owner.post(checklist(item("entry", "Private title", "Private note" + owner.upload(image))))
        owner.sync()
        change_access(owner, limited, "root/outstanding/entry", False, readable=False)
        exchange(*peers)
        transfer(writer, writer.task_id, node_id(writer, "child"))
        writer.task_id = node_id(writer, "child")
        writer.replace_list(task_entries(writer, writer.task_id)[0], "")
        writer.sync()
        exchange(*peers)
        for peer in peers:
            for node in ("root", "child"):
                check(not task_entries(peer, node_id(peer, node)), "removed item restored by move")
            peer.task_id = node_id(peer, "child")
            actions = [row for row in peer.history() if 'data-item-id="entry"' in row]
            if peer is limited:
                check(not actions, "private history of a deleted item became visible")
                check(not peer.request("GET", f"/tasks/{peer.task_id}").get("attachments"), "hidden photo")
            else:
                check(len(actions) == 2, "deleted item history lost")


def test_undo_item_access(server):
    """Check the restored item, not every protected item in the same list."""
    with clients(server, "bob") as peers:
        owner, writer = peers
        owner.post(checklist(item("entry", "First"), item("keep", "Unrelated")))
        exchange(*peers)
        change_access(owner, writer, "root/outstanding/keep", False)
        for writable in (True, False):
            change_access(owner, writer, "root", writable)
            writer.replace_list("First", "Temporary", undo=True)
            step = writer.request("GET", "/tasktrace/undo")["id"]
            writer.request("POST", "/tasktrace/undo", {"id": step})
            check("First" in writer.current_list()["comment"], "a read-only sibling blocked undo")

        change_access(owner, writer, "root", True)
        writer.replace_list("First", "Pending", undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        owner.replace_list("Unrelated", "Peer edit")
        exchange(*peers)
        change_access(owner, writer, "root/outstanding/entry", False)
        writer.request("POST", "/tasktrace/undo", {"id": step}, status=403)
        change_access(owner, writer, "root/outstanding/entry", True)
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            text = peer.current_list()["comment"]
            check("First" in text and "Peer edit" in text, "undo overwrote a protected sibling")

        change_access(owner, writer, "root/outstanding/keep", True)
        remove_item(writer, "entry", undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        change_access(owner, writer, "root/outstanding/entry", False)
        writer.request("POST", "/tasktrace/undo", {"id": step}, status=403)
        check(not task_entries(writer, writer.task_id), "undo ignored a revoked grant")
        change_access(owner, writer, "root/outstanding/entry", True)
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            check(len(task_entries(peer, peer.task_id)) == 1, "re-granted undo lost the item")


def test_legacy_move_projection(server):
    """Legacy sync rewrites the manifest and can retain both copies after a drag."""
    for legacy_edit in (False, True):
        with clients(server, "bob", "carol") as (owner, legacy, other):
            owner.post(checklist(item("entry", "Entry", "Original"), item("keep", "Neighbor")))
            exchange(owner, legacy, other)
            path = owner.folder / "actors" / legacy.name / (legacy.state["device_id"] + ".json")
            old = read_json(path)
            transfer(owner, owner.task_id, node_id(owner, "child"))
            owner.sync()

            def rewrite_manifest():
                manifest = read_json(owner.folder / "manifest.json")
                manifest.pop("item_routes", None)
                write_json(owner.folder / "manifest.json", manifest)
                return manifest

            manifest = rewrite_manifest()
            if legacy_edit:
                # Old peer edited before seeing the move. Its unchanged destination
                # was imported in the same round as its source-vs-empty conflict.
                rows = {row["node_id"]: row for row in old["tasks"]}
                rows["root"]["outstanding"] = rows["root"]["outstanding"].replace("Original", "Legacy edit")
                copied = manifest["base"]["child"]["outstanding"]
                rows["child"]["outstanding"] = copied
                old["base"]["child"]["outstanding"] = copied
                write_json(path, old)
                expected = "Legacy edit"
            else:
                other.replace_list("Original", "Offline edit")
                expected = "Offline edit"
            other.sync()
            rewrite_manifest()
            owner.sync()
            other.sync()
            for peer in (owner, other):
                check(not task_entries(peer, peer.task_id), "legacy sync recreated a source entry")
                row, = task_entries(peer, node_id(peer, "child"))
                check(expected in row and "Original" not in row, "stale destination overwrote an edit")
                check("Neighbor" in peer.current_list()["comment"], "legacy projection changed another item")


def test_undo_move_images(server):
    """Undo never publishes a loose image and never deletes an existing or reused one."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, limited = peers
        image = pixel((80, 90, 100))
        owner.post(checklist(item("entry", "Private title", "Private note" + owner.upload(image))))
        owner.sync()
        change_access(owner, limited, "root/outstanding/entry", False, readable=False)
        exchange(*peers)
        target = node_id(writer, "child")
        transfer(writer, writer.task_id, target, undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        writer.request("POST", "/tasktrace/undo", {"id": step})
        check(not writer.request("GET", f"/tasks/{target}").get("attachments"), "unpublished copy retained")
        owner.replace_list("Private note", "Concurrent edit")
        exchange(*peers)
        for peer in peers:
            check(not peer.request("GET", f'/tasks/{node_id(peer, "child")}').get("attachments"),
                  "undo published a loose image")
            if peer is not limited:
                entry, = task_entries(peer, peer.task_id)
                check("Concurrent edit" in entry, "edit lost after undo")
                peer.check_image(entry, image)
        check(not task_entries(limited, limited.task_id), "undo published a private entry")

    with clients(server, "bob") as (owner, writer):
        first, second = pixel((81, 91, 101)), pixel((82, 92, 102))
        root = writer.task_id
        writer.post(checklist(item("entry", "With photos", writer.upload(first) + writer.upload(second))))
        exchange(owner, writer)
        target = node_id(writer, "child")
        writer.task_id = target
        existing = writer.upload(first)
        transfer(writer, root, target, undo=True)
        moved, = task_entries(writer, target)
        first_image, second_image = re.findall(r"<img[^>]+>", moved)
        check(writer.check_image(first_image, first) == writer.check_image(existing, first), "duplicate upload")
        writer.request("PATCH", f"/tasks/{target}", {"description": second_image})
        step = writer.request("GET", "/tasktrace/undo")["id"]
        writer.request("POST", "/tasktrace/undo", {"id": step})
        writer.check_image(existing, first)
        writer.check_image(writer.request("GET", f"/tasks/{target}")["description"], second)
        exchange(owner, writer)
        owner.task_id = node_id(owner, "child")
        owner.check_image(owner.request("GET", f"/tasks/{owner.task_id}")["description"], second)


def test_legacy_comment_after_downgrade(server):
    """Legacy manifest rewrites cannot withdraw already-published progress."""
    with clients(server, "bob", "carol") as (owner, author, reader):
        image = pixel((110, 87, 212))
        author.post(progress(author.name, "Accepted before downgrade " + author.upload(image)))
        author.sync()
        owner.request("PUT", "/tasktrace/team/permissions", {
            "task_id": owner.task_id, "share_id": owner.share,
            "permissions": [{"username": author.name, "read": False, "write": False}],
        })
        path = owner.folder / "manifest.json"
        manifest = read_json(path)
        check(manifest.pop("accepted_comments", None), "test requires an accepted progress event")
        write_json(path, manifest)
        reader.sync()
        owner.sync()
        for peer in (reader, owner):
            row, = [row for row in peer.history() if "Accepted before downgrade" in row]
            peer.check_image(row, image)


def test_undo_last_move_and_unsaved_image(server):
    for synced in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, limited = peers
            image = pixel((30, 50, 94))
            owner.post(checklist(item("entry", "Private", "Note" + owner.upload(image))))
            owner.sync()
            change_access(owner, limited, "root/outstanding/entry", False, readable=False)
            exchange(*peers)
            child = node_id(writer, "child")
            transfer(writer, writer.task_id, child, undo=True)
            step = writer.request("GET", "/tasktrace/undo")["id"]
            if synced:
                # Compaction removes the now-empty checklist on the source.
                exchange(*peers)
            else:
                draft = writer.root / ".cache" / "tasktrace-drafts" / "draft.json"
                draft.parent.mkdir(parents=True, exist_ok=True)
                body = task_entries(writer, child)[0]
                write_json(draft, {"draft": body})
                error = writer.request("POST", "/tasktrace/undo", {"id": step}, status=409)
                check("草稿" in error.get("detail", ""), "missing draft conflict message")
                check(task_entries(writer, child) == [body], "draft reference lost")
                draft.unlink()
            writer.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)
            for peer in peers:
                check(not task_entries(peer, node_id(peer, "child")), "unexpected row after undo")
                if peer is limited:
                    for node in ("root", "child"):
                        task = peer.request("GET", f"/tasks/{node_id(peer, node)}")
                        check(not task.get("attachments"), f"private photo visible after undo at {node}")
                        check(not task_entries(peer, node_id(peer, node)), "private entry after undo")
                else:
                    entry, = task_entries(peer, peer.task_id)
                    peer.check_image(entry, image)


def test_move_after_item_decision(server):
    """The first sync after a review must not restore an already-moved source."""
    for mover in ("reviewer", "offline", "fresh-edit"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            owner.post(checklist(item("entry", "Heading", "Initial"), item("keep", "Neighbor")))
            exchange(*peers)
            owner.replace_list("Initial", "Selected note")
            writer.replace_list("Initial", "Rejected note")
            owner.sync()
            writer.sync(conflicts=1)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            value, = [o["value"] for o in conflict["options"] if "Selected note" in o["value"]]
            resolve_choice(reviewer, conflict, value)
            if mover == "reviewer":
                # The reviewer drags before another pull applies the decision to the base.
                transfer(reviewer, reviewer.task_id, node_id(reviewer, "child"))
                writer.replace_list("Heading", "Independent edit")
                reviewer.sync()
                writer.sync()
            elif mover == "fresh-edit":
                reviewer.sync()
                transfer(reviewer, reviewer.task_id, node_id(reviewer, "child"))
                reviewer.sync()
                writer.replace_list("Rejected note", "Fresh note")
                writer.sync(conflicts=1)
                latest, = reviewer.sync(conflicts=1)["conflicts"]
                options = [o["value"] for o in latest["options"]]
                check(latest["node_id"] == "child" and len(options) == 2 and
                      any("Fresh note" in v for v in options) and
                      all("Rejected note" not in v for v in options), "latest competing note not isolated")
                selected, = [v for v in options if "Selected note" in v]
                resolve_choice(reviewer, latest, selected)
            else:
                # The other writer moved the row before seeing their option had lost.
                reviewer.sync()
                transfer(writer, writer.task_id, node_id(writer, "child"))
                writer.sync()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check(not task_entries(peer, peer.task_id), "the decision resurrected the old location")
                    check("Neighbor" in peer.current_list()["comment"], "unrelated entry lost")
                    row, = task_entries(peer, node_id(peer, "child"))
                    check("Selected note" in row and "Rejected note" not in row, "a reviewed edit returned")
                    if mover == "reviewer":
                        check("Independent edit" in row, "follow-up edit lost when carrying decision")


def test_move_reused_private_picture(server):
    """Matching bytes preserve a standalone destination upload, not another private item's photo."""
    for existing in ("standalone", "private", "description"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, limited = peers
            image = pixel((104, 50, 50))
            owner.post(checklist(item("entry", "Private title", "Private note" + owner.upload(image))))
            owner.sync()
            change_access(owner, limited, "root/outstanding/entry", False, readable=False)
            owner.task_id = node_id(owner, "child")
            photo = owner.upload(image)
            if existing == "private":
                owner.post(checklist(item("other", "Private target", photo)))
                owner.sync()
                change_access(owner, limited, "child/outstanding/other", False, readable=False)
            elif existing == "description":
                owner.request("PATCH", f"/tasks/{owner.task_id}", {"description": photo})
            exchange(*peers)
            target = node_id(limited, "child")

            def check_view(stage):
                files = limited.request("GET", f"/tasks/{target}").get("attachments") or []
                check(len(files) == (0 if existing == "private" else 1),
                      f"{stage}: wrong visibility for {existing} destination upload")
                for row in files:
                    check(limited.request("GET", f'/tasks/{target}/attachments/{row["id"]}') == image,
                          "wrong bytes after reusing an existing attachment")
                check(not limited.request("GET", f"/tasks/{limited.task_id}").get("attachments"),
                      "reuse receipt exposed the private source")
                rows = limited.request("GET", f"/tasks/{target}/comments?per_page=100")["items"]
                check(not any("Private" in row["comment"] for row in rows), "private activity exposed")
                return [row["id"] for row in files]

            prior = check_view("before move")
            transfer(writer, writer.task_id, node_id(writer, "child"), undo=True)
            writer.sync()
            limited.sync()
            check(check_view("first sync") == prior, "destination file was replaced")
            exchange(*peers)
            check(check_view("after exchange") == prior, "replayed transfer changed file visibility")
            step = writer.request("GET", "/tasktrace/undo")["id"]
            writer.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)
            check(check_view("undo") == prior, "undo changed file visibility")


def test_pending_item_access(server):
    """Withholding one read-only edit must not freeze either direction of the task."""
    for photo, competing in ((False, False), (True, True)):
        with clients(server, "bob", "carol") as peers:
            owner, writer, observer = peers
            owner.post(checklist(item("x", "Original-X", "Memo"), item("y", "Old-Y"), item("z", "Old-Z")))
            exchange(*peers)
            image = pixel((66, 78, 93))
            digest = hashlib.sha256(image).hexdigest()
            writer.replace_list("Original-X", "Held-X")
            if photo:
                writer.replace_list("Memo", "Private-note " + writer.upload(image))
            change_access(owner, writer, "root/outstanding/x", False)

            def activity(peer, label):
                return sum('data-item-id="x"' in row and label in row for row in peer.history())

            held_count = activity(writer, "Held-X")
            check(held_count > 0, "no original pending activity to check")

            def check_private():
                for path in (owner.folder / "actors").glob("*/*.json"):
                    body = path.read_text(encoding="utf-8")
                    check(all(value not in body for value in ("Held-X", "Private-note", digest)),
                          "pending item, activity or image metadata leaked to teamData")
                check(not (owner.folder / "attachments" / digest).exists(), "pending image was uploaded")
                html = writer.current_list()["comment"]
                check("Held-X" in html and activity(writer, "Held-X") == held_count,
                      "lost or duplicated pending item or activity")
                if photo:
                    writer.check_image(html, image)
                for peer in (owner, observer):
                    check(not activity(peer, "Held-X"), "other peer received pending activity")

            writer.sync(pending=True)
            check_private()
            writer.replace_list("Old-Y", "Bob-Y")
            writer.post(progress(writer.name, "Bob-progress"))
            change_task(writer, title="Bob-title")
            owner.replace_list("Old-Z", "Alice-Z")
            owner.post(progress(owner.name, "Alice-progress"))
            if competing:
                owner.replace_list("Original-X", "Alice-X")
            owner.sync()
            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                writer.sync(pending=True)
                owner.sync()
                observer.sync()
                writer.sync(pending=True)
                check_private()
                for peer in peers:
                    html = peer.current_list()["comment"]
                    check("Alice-Z" in html and "Bob-Y" in html, f"{peer.name}: sibling sync stalled")
                    check_task(peer, title="Bob-title")
                    for value in ("Alice-progress", "Bob-progress"):
                        check(sum(value in row for row in peer.history()) == 1,
                              f"{peer.name}: missing or duplicated {value}")
                    if peer is not writer:
                        check(("Alice-X" if competing else "Original-X") in html, "wrong public item")
                base = writer.state["bindings"][0]["base"]["root"]["outstanding"]
                check("Original-X" in base and "Bob-Y" in base and "Alice-Z" in base,
                      "wrong three-way merge base for pending item or its siblings")

            change_access(owner, writer, "root/outstanding/x", True)
            if competing:
                conflict, = writer.sync(conflicts=1)["conflicts"]
                check(conflict["field"] == "outstanding:x", "wrong post-grant conflict")
                choices = [row["value"] for row in conflict["options"]]
                check(len(choices) == 2 and any("Alice-X" in v for v in choices), "missing competing edit")
                held, = [v for v in choices if "Held-X" in v]
                resolve_choice(writer, conflict, held)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    html = peer.current_list()["comment"]
                    check(all(html.count(v) == 1 for v in ("Held-X", "Bob-Y", "Alice-Z")),
                          f"{peer.name}: missing or duplicated restored item")
                    check(activity(peer, "Held-X") == held_count, f"{peer.name}: incorrect restored history")
                    if photo:
                        peer.check_image(html, image)


def test_held_removal_during_review(server):
    """A permission downgrade keeps a local delete through review of a sibling."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        owner.post(checklist(item("x", "Waiting"), item("y", "Other")))
        exchange(*peers)
        remove_item(writer, "x")
        change_access(owner, writer, "root/outstanding/x", False)
        writer.sync(pending=True)
        writer.replace_list("Other", "Member edit")
        owner.replace_list("Other", "Owner edit")
        owner.sync()
        conflict, = writer.sync(pending=True, conflicts=1)["conflicts"]
        check(conflict["field"] == "outstanding:y", "held removal became a conflict")
        value, = [o["value"] for o in conflict["options"] if "Member edit" in o["value"]]
        resolve_choice(writer, conflict, value)
        writer.stop()
        writer.start()
        writer.sync(pending=True)
        check("Waiting" not in writer.current_list()["comment"], "local deletion reverted")
        for peer in (owner, observer):
            peer.sync()
            html = peer.current_list()["comment"]
            check("Waiting" in html and "Member edit" in html, "sibling choice lost or deletion published early")
        change_access(owner, writer, "root/outstanding/x", True)
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            check("Waiting" not in html and "Member edit" in html, "authorized deletion lost")


def test_held_item_visibility(server):
    """Keep an earlier hidden sibling separate from an active revocation."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        owner.post(checklist(item("x", "Before"), item("y", "Visible"), item("w", "Hidden")))
        exchange(*peers)
        change_access(owner, writer, "root/outstanding/w", False, readable=False)
        exchange(*peers)
        image = pixel((62, 4, 7))
        writer.replace_list("Before", "Held edit" + writer.upload(image))
        change_access(owner, writer, "root/outstanding/x", False)
        writer.sync(pending=True)
        writer.replace_list("Visible", "Allowed edit")
        writer.sync(pending=True)
        observer.sync()
        check("Allowed edit" in observer.current_list()["comment"], "pre-existing hidden item blocked sync")
        check("Hidden" not in writer.current_list()["comment"], "unreadable sibling reappeared")
        change_access(owner, writer, "root/outstanding/x", False, readable=False)
        for _ in range(2):
            check(not writer.request("POST", SYNC)["bindings"], "revoked pending edit made visible")
            writer.request("GET", f"/tasks/{writer.task_id}", status=404)
            check(not (owner.folder / "attachments" / hashlib.sha256(image).hexdigest()).exists(),
                  "pending photo leaked during revocation")
        change_access(owner, writer, "root/outstanding/x", False)
        writer.sync(pending=True)
        check("Held edit" in writer.current_list()["comment"], "read grant did not restore the local edit")
        change_access(owner, writer, "root/outstanding/x", True)
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            check("Held edit" in html and "Allowed edit" in html, "pending or public edit lost")
            check(("Hidden" in html) == (peer is not writer), "wrong sibling visibility")
            peer.check_image(html, image)


def test_parallel_writers_during_downgrade(server):
    """Repeated concurrent publications must not lose an unrelated pending photo."""
    with clients(server, "bob", "carol", "dave", "eve") as peers:
        owner, writer = peers[:2]
        owner.post(checklist(item("private", "Pending"), *[item(p.name, f"{p.name}-row-000") for p in peers]))
        exchange(*peers)
        image = pixel((54, 55, 56))
        photo = owner.folder / "attachments" / hashlib.sha256(image).hexdigest()
        writer.replace_list("Pending", "Deferred" + writer.upload(image))
        change_access(owner, writer, "root/outstanding/private", False)
        restarts = {3: writer, 6: peers[3], 9: owner}

        def edit(peer):
            peer.replace_list(f"{peer.name}-row-{iteration - 1:03}", f"{peer.name}-row-{iteration:03}")

        gate = threading.Barrier(len(peers))

        def publish(peer):
            gate.wait(timeout=15)
            peer.sync(pending=(blocked and peer is writer))

        with ThreadPoolExecutor(max_workers=len(peers)) as pool:
            for iteration in range(1, 13):
                blocked = iteration < 10
                if iteration == 10:
                    change_access(owner, writer, "root/outstanding/private", True)
                list(pool.map(edit, peers))
                list(pool.map(publish, peers))
                list(pool.map(publish, peers))
                for peer in peers:
                    body = peer.current_list()["comment"]
                    history = peer.history()
                    for author in peers:
                        value = f"{author.name}-row-{iteration:03}"
                        check(body.count(value) == 1, f"{peer.name}: missing or duplicate {value}")
                        check(sum(value in row and 'data-item-id="' in row for row in history) == 1,
                              f"{peer.name}: incorrect activity count for {value}")
                    visible = peer is writer or not blocked
                    check(("Deferred" in body) == visible, f"{peer.name}: wrong pending view")
                    if visible:
                        peer.check_image(body, image)
                check(photo.exists() != blocked, "wrong publication time for held image")
                if iteration in restarts:
                    restarts[iteration].stop()
                    restarts[iteration].start()


def test_move_after_routed_item_decision(server):
    """A reviewed contributor may still drag from the original pre-review list."""
    for fresh in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            owner.task("Other", owner.task_id)
            owner.post(checklist(item("entry", "Heading", "Initial"), item("keep", "Neighbor")))
            exchange(*peers)
            other, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
            for peer, target, note in ((owner, "child", "Rejected note"), (writer, other, "Selected note")):
                transfer(peer, peer.task_id, node_id(peer, target))
                peer.task_id = node_id(peer, target)
                peer.replace_list("Initial", note)
                peer.sync(conflicts=int(peer is writer))
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            check(conflict["node_id"] == other, "initial review used the wrong list")
            selected, = [o["value"] for o in conflict["options"] if "Selected note" in o["value"]]
            resolve_choice(reviewer, conflict, selected)
            transfer(reviewer, node_id(reviewer, other), node_id(reviewer, "child"))
            reviewer.sync()

            # The original sender did not pull the review or see its temporary location.
            transfer(owner, owner.task_id, node_id(owner, "root"))
            owner.task_id = node_id(owner, "root")
            if fresh:
                owner.replace_list("Rejected note", "Fresh note")
                for peer in (owner, owner, writer, reviewer):
                    conflict, = peer.sync(conflicts=1)["conflicts"]
                    values = [o["value"] for o in conflict["options"]]
                    check(conflict["node_id"] == "root" and len(values) == 2 and
                          any("Selected note" in v for v in values) and
                          any("Fresh note" in v for v in values) and
                          all("Rejected note" not in v for v in values), "fresh conflict lost or stale choice returned")
                selected, = [v for v in values if "Selected note" in v]
                resolve_choice(reviewer, conflict, selected)
            else:
                owner.replace_list("Heading", "Updated title")
                owner.sync()

            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    peer.task_id = node_id(peer, "root")
                    entry, = task_entries(peer, peer.task_id)
                    check("Selected note" in entry and "Rejected note" not in entry, "reviewed note overwritten")
                    check(("Heading" if fresh else "Updated title") in entry, "independent title edit lost")
                    check("Neighbor" in peer.current_list()["comment"], "neighbor lost")
                    for old in ("child", other):
                        check(not task_entries(peer, node_id(peer, old)), "reviewed row duplicated at old list")


def test_multi_field_item_decision(server):
    """Choose independent title/note revisions without dropping the agreed progress."""
    for order in (0, 1, 2):
        with clients(server, "bob", "carol", "dave", "eve") as peers:
            owner, writer, first, second, reviewer = peers
            owner.post(checklist(item("entry", "Heading", "Memo"), item("keep", "Neighbor")))
            exchange(*peers)
            owner.replace_list("Heading", "A-title")
            writer.replace_list("Heading", "B-title")
            image = pixel((123, 32, 71))
            first.replace_list("Memo", "C-note" + first.upload(image))
            alternate = pixel((12, 70, 51))
            second.replace_list("Memo", "D-note" + second.upload(alternate))
            reviewer.replace_list('data-progress="0"', 'data-progress="80"')
            schedules = [(owner, writer, first, second), (owner, second, first, writer),
                         (first, second, owner, writer)]
            for peer in schedules[order]:
                peer.request("POST", SYNC)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            check(conflict["item_fields"] == ["content", "note"], "wrong independent choices")
            variants = [conflict["base"], *[opt["value"] for opt in conflict["options"]]]
            title = next(i for i, value in enumerate(variants) if "B-title" in value)
            selected, rejected, expected = ("D-note", "C-note", alternate) if order == 2 else ("C-note", "D-note", image)
            note = next(i for i, value in enumerate(variants) if selected in value)

            def resolve(fields, status=201):
                choice = dict(conflict_id=conflict["id"], value="", item_choices=fields)
                return reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]),
                                        status=status)

            resolve(dict(content=title), status=422)
            resolve(dict(content=title, note=len(variants)), status=422)
            resolve(dict(content=title, completion=note), status=422)
            check(not resolve(dict(content=title, note=note))["conflicts"], "multi-part decision not applied")
            reviewer.stop()
            reviewer.start()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row, = task_entries(peer, peer.task_id)
                    check(all(v in row for v in ("B-title", selected, 'data-progress="80"')),
                          f"{peer.name}: partial choice or progress lost")
                    check("A-title" not in row and rejected not in row, "obsolete alternative returned")
                    check("Neighbor" in peer.current_list()["comment"], "unrelated entry lost")
                    peer.check_image(row, expected)


def test_item_edit_during_review(server):
    """Revalidate disputed fields while accepting independent, non-conflicting changes."""
    for mode in ("remote", "local", "single", "revised", "new-conflict"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            owner.post(checklist(item("entry", "Title0", "Note0"), item("keep", "Neighbor")))
            exchange(*peers)
            for peer, key in ((owner, "A"), (writer, "B")):
                peer.replace_list("Title0", "Title" + key)
                if mode != "single":
                    peer.replace_list("Note0", "Note" + key)
                peer.request("POST", SYNC)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            values = [conflict["base"], *[opt["value"] for opt in conflict["options"]]]
            title = next(i for i, value in enumerate(values) if "TitleA" in value)
            choice = dict(conflict_id=conflict["id"], value=values[title])
            if mode != "single":
                note = next(i for i, value in enumerate(values) if "NoteB" in value)
                choice.update(value="", item_choices=dict(content=title, note=note))
            def set_progress(peer, number):
                entry, = task_entries(peer, peer.task_id)
                peer.replace_list(entry, entry.replace('data-progress="0"', f'data-progress="{number}"'))

            editor = reviewer if mode == "local" else owner
            set_progress(editor, 30)
            if mode == "revised":
                editor.replace_list("NoteA", "Another-note")
            if editor is not reviewer:
                editor.sync(conflicts=1)
            if mode == "new-conflict":
                set_progress(writer, 70)
                writer.sync(conflicts=1)
            stale = mode in ("revised", "new-conflict")
            response = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]),
                                        status=409 if stale else 201)
            if stale:
                check(response["code"] == 4099, "wrong stale review error")
                fresh, = reviewer.sync(conflicts=1)["conflicts"]
                check(fresh["id"] != conflict["id"], "the new disagreement must remain visible")
                check(("completion" in fresh["item_fields"]) == (mode == "new-conflict"),
                      "incorrect dispute after refresh")
                continue
            reviewer.stop()
            reviewer.start()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row, = task_entries(peer, peer.task_id)
                    check("TitleA" in row and ("Note0" if mode == "single" else "NoteB") in row and
                          'data-progress="30"' in row, f"{mode}: resolution replaced an independent change")
                    check("Neighbor" in peer.current_list()["comment"], "unrelated item lost")


def test_deleted_destination_partial_grant(server):
    """A confirmed deletion must not indefinitely withhold a writable sibling."""
    for restore in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, observer = peers
            destination = "child"
            if restore:
                created = owner.task("Another destination", owner.task_id)
                owner.sync()
                mapping = owner.state["bindings"][0]["node_tasks"]
                destination, = [node for node, task in mapping.items() if task == created]
            owner.post(checklist(item("x", "Initial-x"), item("y", "Initial-y"), item("keep", "Keep")))
            exchange(*peers)
            image = pixel((42, 21, 9))
            digest = hashlib.sha256(image).hexdigest()
            writer.replace_list("Initial-x", "Writer-x")
            writer.replace_list("Initial-y", "Writer-y" + writer.upload(image))
            for key in ("x", "y"):
                change_access(owner, writer, "root/outstanding/" + key, False)
            writer.sync(pending=True)
            transfer(owner, owner.task_id, node_id(owner, "child"), "x")
            transfer(owner, owner.task_id, node_id(owner, destination), "y")
            owner.sync()
            writer.sync(pending=True)
            owner.task_id = node_id(owner, destination)
            remove_item(owner, "y")
            owner.task_id = node_id(owner, "root")
            owner.post(progress(owner.name, "Owner update"))
            writer.post(progress(writer.name, "Writer update"))
            owner.sync()
            observer.sync()
            change_access(owner, writer, "child/outstanding/x", True)

            def outstanding(peer, node):
                task = node_id(peer, node)
                rows = peer.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
                return "".join(row["comment"] for row in rows if CHECKLIST in row["comment"])

            if not restore:
                # A move also leaves a receipt at the old address. That one
                # alone is insufficient to establish a subsequent deletion.
                path = owner.folder / "manifest.json"
                data = read_json(path)
                prefix = hashlib.sha256(owner.share.encode()).hexdigest()[:20]
                suffix = hashlib.sha256((destination + "\0y").encode()).hexdigest()[:36]
                receipt = f"item:{prefix}:{suffix}"
                check(data["accepted_fields"].pop(receipt) == "removed", "missing removal fixture")
                write_json(path, data)
                writer.sync(pending=True)
                html = outstanding(writer, "root")
                check("Writer-x" in html and "Writer-y" in html, "unverified absence released a partial move")
                data = read_json(path)
                data["accepted_fields"][receipt] = "removed"
                write_json(path, data)

            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                writer.sync(pending=True)
                owner.sync()
                observer.sync()
                writer.sync(pending=True)
                for peer in peers:
                    root = outstanding(peer, "root")
                    check("Writer-x" in outstanding(peer, "child") and 'data-id="x"' not in root,
                          "other item's deletion blocked or duplicated the granted edit")
                    check('data-id="y"' not in outstanding(peer, destination), "remote deletion reversed")
                    check(("Writer-y" in root) == (peer is writer), "wrong local pending view")
                    for message in ("Owner update", "Writer update"):
                        check(sum(message in row for row in peer.history()) == 1, "independent progress stalled")
                writer.check_image(outstanding(writer, "root"), image)
                base = writer.state["bindings"][0]["base"]["root"]["outstanding"]
                check("Initial-y" in base and "Writer-y" not in base, "lost original item baseline")
                for path in (owner.folder / "actors").glob("*/*.json"):
                    text = path.read_text(encoding="utf-8")
                    check("Writer-y" not in text and digest not in text, "private item, activity or photo published")
                check(not (owner.folder / "attachments" / digest).exists(), "withheld blob published")

            change_access(owner, writer, destination + "/outstanding/y", True)
            conflict, = writer.sync(conflicts=1)["conflicts"]
            check(conflict["node_id"] == destination and conflict["field"] == "outstanding:y",
                  "delete/edit conflict filed against the wrong task")
            values = [choice["value"] for choice in conflict["options"]]
            check(len(values) == 2 and "" in values, "missing deletion option")
            saved, = [value for value in values if "Writer-y" in value]
            resolve_choice(writer, conflict, saved if restore else "")
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check("Writer-x" in outstanding(peer, "child"), "review discarded unrelated edit")
                    check('data-id="y"' not in outstanding(peer, "root"), "old location revived")
                    body = outstanding(peer, destination)
                    check(body.count('data-id="y"') == int(restore), "review did not persist")
                    if restore:
                        peer.task_id = node_id(peer, destination)
                        peer.check_image(body, image)
                        peer.task_id = node_id(peer, "root")


def test_moved_item_partial_grants(server):
    """Independent moved items must not require simultaneous write grants."""
    for shape in ("same", "split", "join"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, observer = peers
            extra = "child"
            if shape != "same":
                created = owner.task("Second", owner.task_id)
                owner.sync()
                mapping = owner.state["bindings"][0]["node_tasks"]
                extra, = [key for key, value in mapping.items() if value == created]
            source = {"x": "root", "y": extra if shape == "join" else "root"}
            target = {"x": "child", "y": extra if shape == "split" else "child"}
            photos = {"x": pixel((78, 215, 42)), "y": pixel((81, 37, 9))}
            digest = hashlib.sha256(photos["y"]).hexdigest()
            for node in set(source.values()):
                entries = [item(key, "Old-" + key, "Note-" + key) for key in source if source[key] == node]
                owner.task_id = node_id(owner, node)
                owner.post(checklist(item("keep", "Kept"), *entries))
            owner.task_id = node_id(owner, "root")
            exchange(*peers)
            for key, node in source.items():
                writer.task_id = node_id(writer, node)
                writer.replace_list("Note-" + key, "Private-" + key + writer.upload(photos[key]))
                change_access(owner, writer, node + "/outstanding/" + key, False)
            writer.task_id = node_id(writer, "root")
            writer.sync(pending=True)
            for key in source:
                transfer(owner, node_id(owner, source[key]), node_id(owner, target[key]), key)
                owner.sync()
            observer.sync()
            writer.sync(pending=True)
            # A different field changed on a third computer during the downgrade.
            observer.task_id = node_id(observer, "child")
            observer.replace_list('data-id="x"', 'data-id="x" data-done="true"')
            observer.task_id = node_id(observer, "root")
            observer.sync()
            owner.post(progress(owner.name, "Owner message"))
            writer.post(progress(writer.name, "Writer message"))
            owner.sync()

            def verify(peer, partial):
                for text in ("Owner message", "Writer message"):
                    check(sum(text in r for r in peer.history()) == 1, "unrelated progress stalled or duplicated")
                for key in source:
                    local = partial and key == "y" and peer is writer
                    expected = source[key] if local else target[key]
                    visible = local or not partial or key == "x"
                    for node in set(source.values()) | set(target.values()):
                        task = node_id(peer, node)
                        rows = peer.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
                        body = "".join(r["comment"] for r in rows if CHECKLIST in r["comment"])
                        matches = re.findall(rf'<li [^>]*data-id="{key}"[^>]*>.*?</li>', body, re.S)
                        check(len(matches) == int(node == expected), f"{shape}: misplaced or duplicated {key}")
                        activity = sum("Private-" + key in r["comment"] and 'data-item-id="' in r["comment"]
                                       for r in rows)
                        check(activity == int(visible and node == expected), "unexpected pending activity")
                        if not matches:
                            continue
                        entry, = matches
                        check(("Private-" + key in entry) == visible, "wrong pending item visibility")
                        if key == "x":
                            check('data-done="true"' in entry, "simultaneous completion lost")
                        if visible:
                            path, = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", entry)
                            check(path.startswith(f"/tasks/{task}/") and peer.request("GET", path) == photos[key],
                                  "missing or swapped photo")

            change_access(owner, writer, "child/outstanding/x", True)
            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                writer.sync(pending=True)
                owner.sync()
                observer.sync()
                writer.sync(pending=True)
                for peer in peers:
                    verify(peer, True)
                check(not (owner.folder / "attachments" / digest).exists(), "second image published early")
                for path in (owner.folder / "actors").glob("*/*.json"):
                    body = path.read_text(encoding="utf-8")
                    check("Private-y" not in body and digest not in body, "second item leaked")
            change_access(owner, writer, target["y"] + "/outstanding/y", True)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    verify(peer, False)


def test_held_item_independent_move(server):
    """Moving a writable sibling must not block either task or publish a held item."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        visible, private = pixel((16, 20, 31)), pixel((12, 53, 37))
        digest = hashlib.sha256(private).hexdigest()
        owner.post(checklist(item("x", "Original"), item("entry", "Movable", owner.upload(visible)),
                             item("z", "Before")))
        exchange(*peers)
        writer.replace_list("Original", "Deferred" + writer.upload(private))
        change_access(owner, writer, "root/outstanding/x", False)
        writer.sync(pending=True)
        transfer(writer, writer.task_id, node_id(writer, "child"))
        writer.post(progress(writer.name, "Writer-progress"))
        owner.post(progress(owner.name, "Owner-progress"))
        owner.replace_list("Before", "After")
        for attempt in range(2):
            if attempt:
                writer.stop()
                writer.start()
            writer.sync(pending=True)
            owner.sync()
            observer.sync()
            writer.sync(pending=True)
            for peer in peers:
                root = peer.current_list()["comment"]
                check(not task_entries(peer, peer.task_id) and "After" in root, "source did not sync")
                check(("Deferred" in root) == (peer is writer), "wrong pending view")
                if peer is writer:
                    peer.check_image(root, private)
                for message in ("Writer-progress", "Owner-progress"):
                    check(sum(message in row for row in peer.history()) == 1, "unrelated progress stalled")
                dest = node_id(peer, "child")
                moved, = task_entries(peer, dest)
                path, = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", moved)
                check(path.startswith(f"/tasks/{dest}/") and peer.request("GET", path) == visible,
                      "wrong image at the moved sibling")
            check(not (owner.folder / "attachments" / digest).exists(), "private blob was published")
            for path in (owner.folder / "actors").glob("*/*.json"):
                body = path.read_text(encoding="utf-8")
                check("Deferred" not in body and digest not in body, "pending activity or photo leaked")
        change_access(owner, writer, "root/outstanding/x", True)
        exchange(*peers)
        for peer in peers:
            peer.check_image(peer.current_list()["comment"], private)
            check(len(task_entries(peer, node_id(peer, "child"))) == 1, "duplicate after item regrant")


def test_held_item_relocated_grant(server):
    """Only the current item needs a fresh write grant after somebody else moves it."""
    for competing in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, observer = peers
            image = pixel((72, 35, 65))
            digest = hashlib.sha256(image).hexdigest()
            owner.post(checklist(item("entry", "Initial-X", "Old-note"), item("keep", "Keep")))
            exchange(*peers)
            writer.replace_list("Initial-X", "Held-X")
            writer.replace_list("Old-note", "Held-note" + writer.upload(image))
            change_access(owner, writer, "root/outstanding/entry", False)
            writer.sync(pending=True)
            if competing:
                owner.replace_list("Initial-X", "Other-X")
            transfer(owner, owner.task_id, node_id(owner, "child"))
            owner.sync()
            observer.sync()
            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                writer.sync(pending=True)
                check(not (owner.folder / "attachments" / digest).exists(), "early private blob")
                for path in (owner.folder / "actors").glob("*/*.json"):
                    body = path.read_text(encoding="utf-8")
                    check(all(v not in body for v in ("Held-X", "Held-note", digest)), "early private data")
            # The old address is no longer editable from the UI.
            change_access(owner, writer, "child/outstanding/entry", True)
            if competing:
                conflict, = writer.sync(conflicts=1)["conflicts"]
                check(conflict["node_id"] == "child" and conflict["field"] == "outstanding:entry",
                      "wrong conflict location after permission restore")
                values = [row["value"] for row in conflict["options"]]
                check(len(values) == 2 and any("Other-X" in v for v in values), "missing competing title")
                chosen, = [v for v in values if "Held-X" in v]
                resolve_choice(writer, conflict, chosen)
            else:
                writer.sync()
            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                exchange(*peers)
                for peer in peers:
                    check(not task_entries(peer, peer.task_id), "duplicate at obsolete address")
                    check("Keep" in peer.current_list()["comment"], "lost unrelated item")
                    check(not any("Held-X" in row for row in peer.history()), "private edit at old location")
                    dest = node_id(peer, "child")
                    moved, = task_entries(peer, dest)
                    check("Held-X" in moved and "Held-note" in moved, "pending content was lost")
                    path, = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", moved)
                    check(path.startswith(f"/tasks/{dest}/") and peer.request("GET", path) == image,
                          "wrong image after permission restore")
                    rows = peer.request("GET", f"/tasks/{dest}/comments?per_page=100")["items"]
                    check(sum('data-item-id="entry"' in row["comment"] and "Held-X" in row["comment"]
                              for row in rows) == 2, "missing or duplicate transferred activity")
                for path in (owner.folder / "actors").glob("*/*.json"):
                    root, = [task for task in read_json(path)["tasks"] if task["node_id"] == "root"]
                    check(digest not in json.dumps(root), "private attachment published to old location")


def test_held_item_move_retry(server):
    """A pre-marker activity must keep its identity through a retried regrant."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        photo = pixel((21, 36, 43))
        owner.post(checklist(item("entry", "First"), item("sibling", "Remaining")))
        exchange(*peers)
        writer.replace_list("First", "Saved-X" + writer.upload(photo))
        writer.stop()
        with closing(sqlite3.connect(writer.database)) as db:
            uid, text = db.execute(
                "SELECT id,comment FROM task_comments WHERE task_id=? AND comment LIKE ? AND comment LIKE ?",
                (writer.task_id, '%data-item-id="entry"%', '%Saved-X%')).fetchone()
            plain = re.sub(r"<!--tasktrace-team:.*?-->", "", text)
            check(plain != text, "missing fixture marker")
            db.execute("UPDATE task_comments SET comment=? WHERE id=?", (plain, uid))
            db.commit()
        writer.start()
        change_access(owner, writer, "root/outstanding/entry", False)
        writer.sync(pending=True)
        transfer(owner, owner.task_id, node_id(owner, "child"))
        owner.sync()
        writer.sync(pending=True)
        change_access(owner, writer, "child/outstanding/entry", True)
        with (writer.data / "team-sync.json").open("rb"):
            writer.request("POST", SYNC, status=500)
        writer.stop()
        owner.sync()
        observer.sync()
        writer.start()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                check(not task_entries(peer, peer.task_id), "old item returned on retry")
                check(not any("Saved-X" in r for r in peer.history()), "stale activity in source")
                dest = node_id(peer, "child")
                moved, = task_entries(peer, dest)
                check("Saved-X" in moved, "lost edit after retry")
                path, = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", moved)
                check(path.startswith(f"/tasks/{dest}/") and peer.request("GET", path) == photo, "wrong image")
                with closing(sqlite3.connect(peer.database.as_uri() + "?mode=ro", uri=True)) as db:
                    count, = db.execute("SELECT COUNT(*) FROM task_comments WHERE task_id=? AND comment LIKE ? AND comment LIKE ?",
                                        (dest, '%data-item-id="entry"%', '%Saved-X%')).fetchone()
                    check(count == 1, f"{peer.name}: {count} markerless activities on retry")


def test_move_scope_change(server):
    with clients(server, "bob") as (owner, writer):
        shared = writer.task_id
        private = writer.task("Personal")
        writer.task_id = private
        image = pixel((5, 7, 19))
        writer.post(checklist(item("entry", "Transfer", "Private memo" + writer.upload(image))))
        writer.task_id = shared
        prompt = transfer(writer, private, shared, status=409)
        check(prompt["code"] == 4101, "personal item shared without confirmation")
        exchange(writer, owner)
        check(not owner.history() and not writer.history(), "cancel changed shared task")
        check(len(task_entries(writer, private)) == 1, "cancel removed personal item")
        check(not writer.request("GET", f"/tasks/{shared}").get("attachments"), "cancel copied image")
        transfer(writer, private, shared, confirm=True)
        exchange(writer, owner)
        owner.check_image(owner.current_list()["comment"], image)
        check(len(task_entries(owner, owner.task_id)) == 1, "confirmed transfer not visible")
        check(not task_entries(writer, private), "confirmed transfer left original item")
        prompt = transfer(writer, shared, private, status=409)
        check(prompt["code"] == 4101, "shared removal did not warn")
        transfer(writer, shared, private, confirm=True)
        check(len(task_entries(writer, private)) == 1, "shared transfer missing from private task")
        writer.stop()
        writer.start()
        for peer in (writer, owner, writer, owner):
            result = peer.request("POST", SYNC)
            check(not result["conflicts"] and all(not b.get("last_error") for b in result["bindings"]),
                  "cross-scope sync failed")
            check(not task_entries(peer, peer.task_id), "removed shared item returned")
            actions = [text for text in peer.history() if 'data-item-id="entry"' in text]
            check(len(actions) == 2, "missing or repeated transfer activity")
        writer.task_id = private
        writer.check_image(writer.current_list()["comment"], image)


    with clients(server, "bob") as (owner, writer):
        shared = writer.task_id
        other, received, _ = add_other_share(owner, writer)
        writer.post(checklist(item("entry", "Independent")))
        transfer(writer, shared, received, status=409, confirm=True)
        check(not task_entries(owner, other) and not task_entries(writer, received), "cross-share copy")
        check(len(task_entries(writer, shared)) == 1, "cross-share move removed original")


def test_move_permissions(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, limited = peers
        image = pixel((21, 91, 42))
        owner.post(checklist(item("entry", "Restricted", "Only us" + owner.upload(image))))
        owner.sync()
        change_access(owner, limited, "root/outstanding/entry", False, readable=False)
        writer.sync()
        limited.sync()
        check(not task_entries(limited, limited.task_id), "unexpected original access")
        transfer(writer, writer.task_id, node_id(writer, "child"))
        for key in ("root/outstanding/entry", "child"):
            change_access(owner, writer, key, False)
            writer.sync(pending=True)
            writer.stop()
            writer.start()
            writer.sync(pending=True)
            owner.sync()
            check(not task_entries(writer, writer.task_id), "source restored while move still pending")
            check(len(task_entries(writer, node_id(writer, "child"))) == 1, "pending move lost")
            check(len(task_entries(owner, owner.task_id)) == 1, "published only removal")
            check(not task_entries(owner, node_id(owner, "child")), "published only addition")
            change_access(owner, writer, key, True)
        exchange(*peers)
        for peer in peers:
            check(not task_entries(peer, peer.task_id), "move left duplicate")
            peer.task_id = node_id(peer, "child")
            if peer is limited:
                check(not task_entries(peer, peer.task_id), "move granted read access")
                check(not peer.request("GET", f"/tasks/{peer.task_id}").get("attachments"), "private photo")
                check(not any("Restricted" in row for row in peer.history()), "private activity")
            else:
                peer.check_image(peer.current_list()["comment"], image)


def test_move_and_edit(server):
    for edit_first in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, late = peers
            owner.post(checklist(item("entry", "Start", "Old note"), item("neighbor", "Keep")))
            exchange(*peers)
            for i, peer in enumerate(peers):
                peer.request("PUT", f"/tasktrace/tasks/{peer.task_id}/priority",
                             dict(outstanding_id="entry", priority=i))
            image = pixel((35, 49, 51))
            transfer(owner, owner.task_id, node_id(owner, "child"))
            writer.replace_list("Old note", "New note" + writer.upload(image))
            late.replace_list('data-id="entry"', 'data-id="entry" data-done="true"')
            first, second = (writer, owner) if edit_first else (owner, writer)
            first.sync()
            second.sync()
            late.sync()
            exchange(*peers)
            for i, peer in enumerate(peers):
                check(not task_entries(peer, peer.task_id), "original returned")
                check("Keep" in peer.current_list()["comment"], "unrelated item lost")
                peer.task_id = node_id(peer, "child")
                entry, = task_entries(peer, peer.task_id)
                check('data-done="true"' in entry and "New note" in entry, "concurrent edit lost")
                check(f'data-priority="{i}"' in entry, f"{peer.name}: priority lost: {entry}")
                peer.check_image(entry, image)


def test_concurrent_item_moves(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        owner.task("Second child", owner.task_id)
        owner.post(checklist(item("entry", "Original", "Original note")))
        exchange(*peers)
        other, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
        transfer(owner, owner.task_id, node_id(owner, "child"))
        transfer(writer, writer.task_id, node_id(writer, other))
        late.replace_list("Original note", "Updated by third member")
        owner.sync()
        writer.sync()
        late.sync()
        exchange(*peers)
        for node in (other, "root", "child"):
            for peer in peers:
                entries = [(key, entry) for key in ("root", "child", other)
                           for entry in task_entries(peer, node_id(peer, key))]
                check(len(entries) == 1 and entries[0][0] == node, f"duplicate after drags: {entries}")
                check("Updated by third member" in entries[0][1], "stale item after repeated moves")
            if node != "child":
                target = "root" if node == other else "child"
                transfer(late, node_id(late, node), node_id(late, target))
                exchange(late, writer, owner)


def reorder_item(peer, key, before, *, undo=False):
    peer.request("POST", f"/tasks/{peer.task_id}/outstanding/move",
                 dict(item_id=key, target_task_id=peer.task_id, before_item_id=before), undo=undo)


def verify_item_order(peer, expected):
    text = peer.current_list()["comment"]
    actual = re.findall(r'data-id="([^"]+)"', text)
    check(actual == list(expected), f"{peer.name}: expected {expected}, got {actual}")


def test_interleaved_drags(server):
    """An adjacent swap must identify which item crossed the stationary neighbor."""
    for first, expected, undo in (("ac", "fbacde", False), ("ce", "afbdce", True), ("dc", "afbdce", True)):
        for reverse in (False, True):
            with clients(server, "bob", "carol") as peers:
                owner, writer, reader = peers
                owner.post(checklist(*(item(k, "item-" + k) for k in "abcdef")))
                exchange(*peers)
                reorder_item(owner, *first, undo=True)
                step = owner.request("GET", "/tasktrace/undo")["id"]
                reorder_item(writer, "f", "b")
                reader.replace_list("item-c", "Independent edit")
                if reverse:
                    writer.sync()
                    owner.stop()
                    owner.start()
                for peer in reversed(peers) if reverse else peers:
                    peer.sync()
                exchange(*peers)
                for peer in peers:
                    verify_item_order(peer, expected)
                    check("Independent edit" in peer.current_list()["comment"], "drag lost another writer's edit")
                # If the original block started at the edge, the new F before
                # it makes the user's old position ambiguous. Never guess it.
                owner.request("POST", "/tasktrace/undo", {"id": step}, status=201 if undo else 409)
                exchange(*peers)
                for peer in peers:
                    verify_item_order(peer, "afbcde" if undo else expected)
                    check("Independent edit" in peer.current_list()["comment"], "undo replaced another writer's edit")


def test_canceled_drag_after_grant(server):
    """A second drag can cancel the first even though it used a different row."""
    for independent in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(k, "item-" + k) for k in "abcdef")))
            exchange(*peers)
            reorder_item(writer, "a", "c")
            reorder_item(writer, "b", "c")
            verify_item_order(writer, "abcdef")
            if independent:
                reorder_item(writer, "d", "c")
            change_access(owner, writer, "root/outstanding/a", False)
            reorder_item(other, "a", "")
            other.sync()
            writer.sync()
            writer.stop()
            owner.sync()
            expected = "bdcefa" if independent else "bcdefa"
            verify_item_order(owner, expected)
            change_access(owner, writer, "root/outstanding/a", True)
            writer.start()
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, expected)


def test_concurrent_move_after_destination_removal(server):
    """A late second drag must not split edits across a deleted and a new destination."""
    for edit_first, discard, again in ((False, False, False), (True, False, False), (True, True, True)):
        with clients(server, "bob", "carol", "dave") as peers:
            owner, mover, editor, limited = peers
            owner.task("Other", owner.task_id)
            original, extra = pixel((61, 51, 81)), pixel((62, 52, 82))
            owner.post(checklist(item("entry", "Title", "Memo" + owner.upload(original)), item("keep", "Neighbor")))
            owner.sync()
            change_access(owner, limited, "root/outstanding/entry", False, readable=False)
            exchange(*peers)
            other, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}

            transfer(owner, owner.task_id, node_id(owner, "child"))
            owner.task_id = node_id(owner, "child")
            owner.sync()
            remove_item(owner, "entry")
            owner.sync()
            transfer(mover, mover.task_id, node_id(mover, other))
            mover.task_id = node_id(mover, other)
            mover.replace_list("Memo", "Changed" + mover.upload(extra))
            stamp = "2026-12-18T11:11:11Z"
            editor.replace_list('data-id="entry"', f'data-id="entry" data-done="true" data-completed-at="{stamp}"')
            entry, = task_entries(editor, editor.task_id)
            editor.replace_list(entry, entry.replace('data-progress="0"', 'data-progress="65"'))
            first, second = (editor, mover) if edit_first else (mover, editor)
            first.sync(conflicts=1)
            second.sync(conflicts=1)
            destination = other
            if again:
                # A further drag during review must not implicitly choose to keep the item.
                destination = "root"
                transfer(mover, mover.task_id, node_id(mover, destination))
                mover.sync(conflicts=1)
            limited.sync()
            conflict, = owner.sync(conflicts=1)["conflicts"]
            values = [opt["value"] for opt in conflict["options"]]
            check(conflict["node_id"] == destination and len(values) == 2 and "" in values,
                  "expected deletion vs one combined item at the last destination")
            kept, = [value for value in values if value]
            expected = ("Changed", stamp, 'data-done="true"', 'data-progress="65"')
            check(all(v in kept for v in expected) and kept.count("<img") == 2, "incomplete review option")
            resolve_choice(owner, conflict, "" if discard else kept)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    for node in {"root", "child", other} - {destination}:
                        check(not task_entries(peer, node_id(peer, node)), "retired copy returned")
                    peer.task_id = node_id(peer, "root")
                    check("Neighbor" in peer.current_list()["comment"], "unrelated row lost")
                    target = node_id(peer, destination)
                    rows = task_entries(peer, target)
                    if peer is limited:
                        check(not peer.request("GET", f"/tasks/{target}").get("attachments"), "private photo exposed")
                    if discard or peer is limited:
                        check(not rows, "deleted or hidden item became visible")
                        continue
                    row, = rows
                    check(all(v in row for v in expected), f"{peer.name}: missing independent updates")
                    paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", row)
                    check(len(paths) == 2 and all(p.startswith(f"/tasks/{target}/") for p in paths) and
                          {peer.request("GET", p) for p in paths} == {original, extra}, "moved photos lost or misrouted")


def test_multiline_note_edits(server):
    """A late independent picture or caption must survive either choice and the next sync."""
    pictures = {key: pixel((72, 23 + i * 31, 148)) for i, key in enumerate("ABC")}
    hashes = {hashlib.sha256(data).hexdigest(): key for key, data in pictures.items()}
    # Initial, Alice, Bob, Carol (during review), expected after selecting Bob.
    cases = {
        "inline": ("Draft@AEnd|Tail", "New@AEnd|Tail", "Draft@BEnd|Tail", "Draft@AFinal|Tail", "New@BFinal|Tail"),
        "append": ("Draft|Tail", "New|Tail", "Draft@B|Tail", "Draft|Footer", "New@B|Footer"),
        "remove": ("Draft@A|Tail", "New@A|Tail", "Draft|Tail", "Draft@A|Footer", "New|Footer"),
        "lines": ("One~Two|Tail", "First~Two|Tail", "One~Second|Tail", "One~Two|Footer", "First~Second|Footer"),
        "caption": ("Draft@A|Tail", "Left@A|Tail", "Right@A|Tail", "Draft@C|Footer", "Right@C|Footer"),
        "photo": ("Draft@A~End|Tail", "Draft@C~End|Tail", "Draft@B~End|Tail", "New@A~Last|Tail", "New@B~Last|Tail"),
    }

    def draft(tags, index):
        def render(key):
            value = cases[key][index].replace("|", "</p><p>").replace("~", "<br/>")
            return re.sub(r"@([ABC])", lambda match: tags[match[1]], value)
        return checklist(*(item(key, key, render(key)) for key in cases))

    def note(value):
        body, = re.findall(r"<aside[^>]*><p>(.*?)</p></aside>", value, re.S)
        return body.replace("</p><p>", "|").replace("<br/>", "~")

    with clients(server, "bob", "carol", "eve") as peers:
        owner, writer, late, reviewer = peers
        owner.post(draft({"A": owner.upload(pictures["A"])}, 0))
        exchange(*peers)
        for index, peer in enumerate((owner, writer, late), 1):
            html = peer.current_list()["comment"]
            key = "CBC"[index - 1]
            tags = {"A": re.search(r"<img\b[^>]*>", html)[0], key: peer.upload(pictures[key])}
            peer.replace_list(html, draft(tags, index))
            peer.sync(conflicts=0 if peer is owner else 2)
            if peer is writer:
                reviewer.sync(conflicts=2)

        choices = []
        for conflict in reviewer.sync(conflicts=2)["conflicts"]:
            key = conflict["field"].removeprefix("outstanding:")
            versions = {}
            for option in conflict["options"]:
                value = option["value"]
                actual = re.sub(r'<img\b[^>]*src="tasktrace-team-attachment:([a-f0-9]{64})"[^>]*>',
                                lambda match: "@" + hashes[match[1]], note(value))
                versions[actual] = value
            expected = cases[key][-1]
            other = {"caption": "Left@C|Footer", "photo": "New@C~Last|Tail"}[key]
            check(set(versions) == {expected, other}, f"{key}: lost independent edit during review: {list(versions)}")
            choices.append(dict(conflict_id=conflict["id"], value=versions[expected]))
        result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
        check(not result["conflicts"], "note review did not settle")
        for cycle in range(2):
            if cycle:
                late.stop()
                late.start()
                owner.replace_list("First", "Followup")
                writer.replace_list("Second", "Checked")
            exchange(*reversed(peers))
            for peer in peers:
                html = peer.current_list()["comment"]
                for key, versions in cases.items():
                    row, = re.findall(f'<li [^>]*data-id="{key}"[^>]*>(.*?)</li>', html, re.S)
                    expected = "Followup~Checked|Footer" if cycle and key == "lines" else versions[-1]
                    images = re.findall(r"<img\b[^>]*>", row)
                    check(re.sub(r"<img\b[^>]*>", "@", note(row)) == re.sub(r"@[ABC]", "@", expected),
                          f"{peer.name}: wrong text or image position in {key}")
                    for tag, letter in zip(images, re.findall(r"@([ABC])", expected)):
                        peer.check_image(tag, pictures[letter])


def test_multiline_published_note_pictures(server):
    """Keep a separately published append when an offline caption and picture arrive."""
    pictures = {key: pixel((17, 40 + i * 21, 115)) for i, key in enumerate("ABCD")}
    hashes = {hashlib.sha256(data).hexdigest(): key for key, data in pictures.items()}

    def draft(first, replacement, caption="Memo"):
        return checklist(item("first", "First", "Heading</p><p>" + caption + first + "<br/>Tail"),
                         item("replace", "Replace", caption + replacement + "</p><p>Tail"))

    with clients(server, "bob", "carol", "eve") as peers:
        owner, writer, offline, reviewer = peers
        owner.post(draft("", owner.upload(pictures["D"])))
        exchange(*peers)
        for peer, caption, key in ((owner, "Left", "A"), (offline, "Right", "B")):
            tag = peer.upload(pictures[key])
            peer.replace_list(peer.current_list()["comment"], draft(tag, tag, caption))
        html = writer.current_list()["comment"]
        old, = re.findall(r"<img\b[^>]*>", html)
        extra = writer.upload(pictures["C"])
        writer.replace_list(html, draft(extra, old + extra))
        owner.sync()
        writer.sync()
        exchange(owner, writer, reviewer)
        offline.sync(conflicts=2)
        choices = []
        for conflict in reviewer.sync(conflicts=2)["conflicts"]:
            options = {}
            for option in conflict["options"]:
                keys = re.findall(r"tasktrace-team-attachment:([a-f0-9]{64})", option["value"])
                options["".join(hashes[digest] for digest in keys)] = option["value"]
            check(set(options) == {"AC", "BC"}, f"missing independent photo: {list(options)}")
            choices.append(dict(conflict_id=conflict["id"], value=options["BC"]))
        result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
        check(not result["conflicts"], "published picture conflict persisted")
        exchange(*peers)
        html = writer.current_list()["comment"]
        tags = re.findall(r"<img\b[^>]*>", html)
        check(len(tags) == 4 and html.count("Right") == 2, "lost selected captions or pictures")
        writer.check_image(tags[1], pictures["C"])
        writer.replace_list(tags[1], "")
        for _ in range(2):
            exchange(*reversed(peers))
            for peer in peers:
                html = peer.current_list()["comment"]
                tags = re.findall(r"<img\b[^>]*>", html)
                check(len(tags) == 2 and html.count("Right") == 2, f"{peer.name}: removed picture restored")
                for tag in tags:
                    peer.check_image(tag, pictures["B"])


def test_hidden_branch_after_restore(server):
    """Undoing a parent deletion must not invent an unsent edit on a restricted copy."""
    for edited in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, restricted = peers
            leaf = owner.task("Leaf", node_id(owner, "child"))
            owner.sync()
            exchange(*peers)
            node, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
            local = node_id(restricted, node)
            if edited:
                restricted.request("PATCH", f"/tasks/{local}", {"status": "hold"})
            move_tree(owner, leaf, owner.task_id)
            owner.request("DELETE", f"/tasks/{node_id(owner, 'child')}", undo=True)
            undo = owner.request("GET", "/tasktrace/undo")["id"]
            writer.request("PATCH", f"/tasks/{node_id(writer, node)}", {"title": "Updated leaf"})
            change_access(owner, restricted, node, False, readable=False)
            owner.sync()
            writer.sync()
            restricted.sync(pending=edited)
            restricted.stop()
            owner.request("POST", "/tasktrace/undo", {"id": undo})
            owner.sync()
            restricted.start()
            for _ in range(2):
                restricted.sync(pending=edited)
                restricted.request("GET", f"/tasks/{local}", status=404)
            change_access(owner, restricted, node, True)
            exchange(*peers)
            for peer in peers:
                row = peer.request("GET", f"/tasks/{node_id(peer, node)}")
                check(row["title"] == "Updated leaf", "remote change lost after grant")
                check(row["status"] == ("hold" if edited else "to-do"), "wrong pending status after grant")
                check(not peer.state["bindings"][0].get("hidden_clean"), "stale receipt after grant")


def test_move_under_new_parent_before_removal(server):
    """The owner's move and new parent may arrive in the same publication as a deletion."""
    with clients(server, "bob", "carol") as peers:
        owner, member, other = peers
        leaf = owner.task("Leaf", node_id(owner, "child"))
        exchange(*peers)
        node, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
        ids = {peer: node_id(peer, node) for peer in peers}
        target = owner.task("Just created", owner.task_id)
        move_tree(owner, leaf, target)
        owner.request("DELETE", f"/tasks/{node_id(owner, 'child')}", undo=True)
        member.request("PATCH", f"/tasks/{ids[member]}", {"title": "Member update"})
        other.request("PATCH", f"/tasks/{ids[other]}", {"description": "Second update"})
        owner.sync()
        member.sync()
        row = member.request("GET", f"/tasks/{ids[member]}")
        check(row["title"] == "Member update", "first sync hid the moved task")
        other.sync()
        row = other.request("GET", f"/tasks/{ids[other]}")
        check(row["title"] == "Member update" and "Second update" in row["description"],
              "updates were stranded before the new parent had a local id")
        owner.sync()
        member.stop()
        member.start()
        exchange(*peers)
        for peer in peers:
            row = peer.request("GET", f"/tasks/{ids[peer]}")
            check(row["title"] == "Member update" and "Second update" in row["description"], "moved branch regressed")
            check(len(peer.state["bindings"][0]["node_tasks"]) == 4, "moved task duplicated")
            peer.request("GET", f"/tasks/{node_id(peer, 'child')}", status=404)


def test_owner_move_before_parent_removal(server):
    """A moved branch stays live after its former shared parent disappears."""
    with clients(server, "bob", "carol", "dave") as peers:
        owner, member, editor, restricted = peers
        leaf = owner.task("Leaf", node_id(owner, "child"))
        owner.sync()
        exchange(*peers)
        node, = set(owner.state["bindings"][0]["node_tasks"]) - {"root", "child"}
        original = {p: node_id(p, node) for p in peers}
        project = member.request("POST", "/projects", {"title": "Personal project"})["id"]
        private = member.request("POST", f"/projects/{project}/tasks", {"title": "My folder"})["id"]
        move_tree(member, original[member], private, project=project)

        move_tree(owner, leaf, owner.task_id)
        owner.request("DELETE", f'/tasks/{node_id(owner, "child")}', undo=True)
        undo = owner.request("GET", "/tasktrace/undo")["id"]
        member.request("PATCH", f"/tasks/{original[member]}", {"title": "Updated leaf"})
        editor.request("PATCH", f"/tasks/{original[editor]}", {"description": "Independent edit"})
        change_access(owner, restricted, node, False, readable=False)
        owner.sync()
        for peer in peers[1:]:
            peer.sync()
            peer.request("GET", f'/tasks/{node_id(peer, "child")}', status=404)

        exchange(*peers)
        restricted.request("GET", f"/tasks/{original[restricted]}", status=404)
        for peer in (owner, member, editor):
            ids = peer.state["bindings"][0]["node_tasks"]
            check(len(ids) == 3 and ids[node] == original[peer], "lost, duplicated or shared a private task")
            expected = project if peer is member else peer.project
            rows = peer.request("GET", f"/projects/{expected}/tasks?per_page=100")["items"]
            row, = [row for row in rows if row["id"] == ids[node]]
            check(row["title"] == "Updated leaf" and "Independent edit" in row["description"],
                  f"{peer.name}: edits stranded under the old parent")
            check(row["project_id"] == expected, "project changed")
            if peer is member or peer is owner:
                parents = [p["id"] for p in (row["related_tasks"] or {}).get("parenttask", [])]
                check(parents == [private if peer is member else peer.task_id], "personal parent changed")

        change_access(owner, restricted, node, True)
        restricted.sync()
        row = restricted.request("GET", f"/tasks/{original[restricted]}")
        check(row["title"] == "Updated leaf" and "Independent edit" in row["description"], "stale after grant")
        added = editor.task("Child of the moved task", original[editor])
        editor.sync()
        exchange(*peers)
        owner.request("POST", "/tasktrace/undo", {"id": undo})
        owner.sync()
        exchange(*peers)
        child, = set(editor.state["bindings"][0]["node_tasks"]) - {"root", "child", node}
        check(node_id(editor, child) == added, "new child replaced")
        for peer in peers:
            row = peer.request("GET", f"/tasks/{node_id(peer, child)}")
            parents = [p["id"] for p in (row["related_tasks"] or {}).get("parenttask", [])]
            check(parents == [original[peer]] and row["title"] == "Child of the moved task",
                  f"{peer.name}: new child attached to the wrong parent")
            check(row["project_id"] == (project if peer is member else peer.project), "wrong local project")


def test_restore_after_local_project_move(server):
    """Restoring a deleted branch follows the recipient's current local parent."""
    with clients(server, "bob", "carol") as peers:
        owner, member, other = peers
        branch = owner.task("Branch", node_id(owner, "child"))
        leaf = owner.task("Leaf", branch)
        independent = owner.task("Separate leaf", branch)
        owner.sync()
        exchange(*peers)
        ids = owner.state["bindings"][0]["node_tasks"]
        top, = [key for key, value in ids.items() if value == branch]
        bottom, = [key for key, value in ids.items() if value == leaf]
        independent_node, = [key for key, value in ids.items() if value == independent]
        before = {p: p.state["bindings"][0]["node_tasks"] for p in peers}
        separate = other.request("POST", "/projects", {"title": "Separate"})["id"]
        move_tree(other, before[other][top], 0, project=separate)
        filed = member.request("POST", "/projects", {"title": "Independently filed"})["id"]
        member.request("PATCH", f"/tasks/{before[member][independent_node]}", {"project_id": filed})
        member.request("PATCH", f"/tasks/{before[member][bottom]}", {"description": "Saved offline"})
        owner.request("DELETE", f"/tasks/{branch}", undo=True)
        undo = owner.request("GET", "/tasktrace/undo")["id"]
        for peer in peers:
            peer.sync()
            peer.request("GET", f"/tasks/{before[peer][bottom]}", status=404)
        target = member.request("POST", "/projects", {"title": "Destination"})["id"]
        move_tree(member, node_id(member, "child"), 0, project=target)
        def positions(task):
            with closing(sqlite3.connect(member.database.as_uri() + "?mode=ro", uri=True)) as db:
                return db.execute("SELECT v.project_id, v.id, p.position FROM task_positions p "
                                  "JOIN project_views v ON v.id = p.project_view_id "
                                  "WHERE p.task_id = ? ORDER BY v.id", (task,)).fetchall()
        member.sync()
        parent_order = positions(node_id(member, "child"))
        member.stop()
        owner.request("POST", "/tasktrace/undo", {"id": undo})
        owner.sync()
        member.start()
        exchange(*peers)
        exchange(*peers)
        check(parent_order and positions(node_id(member, "child")) == parent_order, "existing ordering changed")
        check(member.request("GET", f"/tasks/{before[member][independent_node]}")["project_id"] == filed,
              "an intentional cross-project link was overwritten")
        for node in (top, bottom):
            order = positions(before[member][node])
            check(order and {row[0] for row in order} == {target}, "stale project view after restore")
        for peer in peers:
            check(peer.state["bindings"][0]["node_tasks"] == before[peer], "changed task identities")
            expected = {owner: owner.project, member: target, other: separate}[peer]
            for node, parent in ((top, "child"), (bottom, top)):
                task = peer.request("GET", f"/tasks/{before[peer][node]}")
                check(task["project_id"] == expected, f"{peer.name}: restored into wrong project")
                parents = [p["id"] for p in (task["related_tasks"] or {}).get("parenttask", [])]
                want = [] if peer is other and node == top else [before[peer][parent]]
                check(parents == want, f"{peer.name}: incorrect local parent after restore")
                if node == bottom:
                    check("Saved offline" in task["description"], "offline change lost during project move")


def test_adjacent_order_changes(server):
    """Moving the next row elsewhere must not drag either adjacent block along with it."""
    for first, anchor, second, other, expected, restored in (
        ("a", "d", "f", "d", "bcafde", "abcfde"),
        ("a", "d", "d", "", "bcaefd", "abcefd"),
    ):
        for reverse in (False, True):
            with clients(server, "bob", "carol") as peers:
                owner, writer, reader = peers
                owner.post(checklist(*(item(key, "item-" + key) for key in "abcdef")))
                exchange(*peers)
                reorder_item(owner, first, anchor, undo=True)
                step = owner.request("GET", "/tasktrace/undo")["id"]
                reorder_item(writer, second, other)
                reader.replace_list("item-b", "Peer edit")
                for peer in reversed(peers) if reverse else peers:
                    peer.sync()
                exchange(*peers)
                for peer in peers:
                    verify_item_order(peer, expected)
                owner.request("POST", "/tasktrace/undo", {"id": step})
                exchange(*peers)
                for peer in peers:
                    verify_item_order(peer, restored)
                    check("Peer edit" in peer.current_list()["comment"], "lost unrelated edit")


def test_order_after_access_change(server):
    """Keep an offline drag local until both the item and its task are writable again."""
    for mode in ("item", "task", "hidden", "sibling"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(key, "item-" + key) for key in "abcdef")))
            exchange(*peers)
            reorder_item(writer, "a", "d", undo=True)
            target = "root/outstanding/d" if mode == "sibling" else "root/outstanding/a"
            if mode == "task":
                target = "root"
            change_access(owner, writer, target, False, readable=mode != "hidden")
            reorder_item(owner, "f", "d")
            other.replace_list("item-b", "Unrelated edit")
            owner.sync()
            for _ in range(2):
                writer.sync(pending=mode != "sibling")
                other.sync()
                owner.sync()
                for peer in (owner, other):
                    verify_item_order(peer, "bcafde" if mode == "sibling" else "abcfde")
                if mode == "hidden":
                    verify_item_order(writer, "bcfde")
                writer.stop()
                writer.start()
            change_access(owner, writer, target, True)
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, "bcafde")
                check("Unrelated edit" in peer.current_list()["comment"], "grant lost a peer's text")
            # Once committed, never replay the old drag over a subsequent one.
            reorder_item(owner, "a", "b")
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, "abcfde")


def test_block_order_after_access_change(server):
    """Do not reverse a group of rows moved together before losing write access."""
    for moves, expected in (
        (("ad", "bd"), "cabdef"),
        (("db", "eb"), "adebcf"),
        (("ad", "fa"), "bcfade"),
        (("ae", "ba"), "cdbaef"),
        (("fb", "ef"), "aefbcd"),
    ):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(key, "item-" + key) for key in "abcdef")))
            exchange(*peers)
            for key, anchor in moves:
                reorder_item(writer, key, anchor)
            verify_item_order(writer, expected)
            change_access(owner, writer, "root", False)
            writer.sync(pending=True)
            other.replace_list("item-c", "Peer edit")
            other.sync()
            owner.sync()
            verify_item_order(owner, "abcdef")
            writer.stop()
            writer.start()
            writer.sync(pending=True)
            change_access(owner, writer, "root", True)
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, expected)
                check("Peer edit" in peer.current_list()["comment"], "delayed ordering lost peer text")


def test_order_hidden_neighbor(server):
    """A delayed reorder and an immediately published drag must keep the same private slots."""
    for delayed in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(key, "item-" + key) for key in "axbcde")))
            owner.sync()
            change_access(owner, writer, "root/outstanding/x", False, readable=False)
            exchange(*peers)
            verify_item_order(writer, "abcde")
            reorder_item(writer, "a", "d")
            if delayed:
                change_access(owner, writer, "root/outstanding/a", False)
                writer.sync(pending=True)
                change_access(owner, writer, "root/outstanding/a", True)
            exchange(*peers)
            verify_item_order(owner, "bxcade")
            verify_item_order(other, "bxcade")
            verify_item_order(writer, "bcade")


def test_cancel_order_before_access_change(server):
    for mode in ("undo", "back", "published"):
        with clients(server, "bob") as (owner, writer):
            owner.post(checklist(*(item(key, "item-" + key) for key in "abcdef")))
            exchange(owner, writer)
            reorder_item(writer, "a", "d", undo=True)
            if mode == "published":
                exchange(owner, writer)
            if mode == "back":
                reorder_item(writer, "a", "b")
            else:
                writer.request("POST", "/tasktrace/undo", {"id": writer.request("GET", "/tasktrace/undo")["id"]})
            change_access(owner, writer, "root/outstanding/a", False)
            writer.sync(pending=mode == "published")
            owner.sync()
            verify_item_order(owner, "bcadef" if mode == "published" else "abcdef")
            writer.stop()
            writer.start()
            change_access(owner, writer, "root/outstanding/a", True)
            exchange(owner, writer)
            for peer in (owner, writer):
                verify_item_order(peer, "abcdef")


def test_parallel_paired_pictures(server):
    """An earlier stand-alone picture stays in both paired revisions after another writer joins."""
    for i, order in enumerate(((0, 1, 2), (2, 0, 1), (1, 2, 0), (2, 1, 0), (0, 2, 1), (1, 0, 2))):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, _, _, reviewer = peers
            owner.post(checklist(item("entry", "Heading", "Memo")))
            exchange(*peers)
            images = {k: pixel((n * 40 + 11, 73, 90)) for n, k in enumerate("ABC")}
            digests = {k: hashlib.sha256(v).hexdigest() for k, v in images.items()}
            for key, peer, caption in zip("ABC", peers, ("Left", "Right", "Memo")):
                peer.replace_list("Memo", caption + peer.upload(images[key]))
            for n in order:
                peers[n].request("POST", SYNC)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            choices = [option["value"] for option in conflict["options"]]
            check(len(choices) == 2, "independent photo produced a third revision")
            for caption, expected in (("Left", "AC"), ("Right", "BC")):
                value, = [c for c in choices if caption in c]
                check(value.count("<img ") == 2 and all(digests[k] in value for k in expected),
                      f"{order}: wrong photos for {caption}")
            caption, expected = ("Left", "AC") if i % 2 else ("Right", "BC")
            reviewer.stop()
            reviewer.start()
            resolve_choice(reviewer, conflict, next(c for c in choices if caption in c))
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row, = task_entries(peer, peer.task_id)
                    paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", row)
                    check(caption in row and len(paths) == 2 and
                          {peer.request("GET", p) for p in paths} == {images[k] for k in expected},
                          f"{order}: {peer.name} lost the selected caption or its pictures")


def test_item_inline_pictures_offline(server):
    """After a restart, merge separate caption/photo changes and preserve completion and progress."""
    images = {key: pixel((30 * i + 55, 127, 22)) for i, key in enumerate("ABCD")}

    def body(tags, version):
        a, b = tags["A"], tags["B"]
        c, d = tags.get("C", ""), tags.get("D", "")
        notes = {
            "first": ("", c, d),
            "append": ("Intro", "Intro" + c, "Intro" + d),
            "caption": ("Left" + a + "Right", "Revised" + a + "Right", "Left" + d + "Right"),
            "remove": ("Original" + a, "Original", "Renamed" + a),
            "separate": ("Start" + a + "End" + b, "Start" + c + "End" + b, "Start" + a + "End" + d),
            "append-and-remove": ("Start" + a, "Start" + a + c, "Start"),
            "new-tail": ("Initial", "Updated", "Initial" + d),
            "new-head": ("Before", c + "Before", "After"),
            "review": ("Review" + a, "Review" + c, "Review" + d),
        }
        return checklist(*(item(name, name, revisions[version]) for name, revisions in notes.items()))

    for order in (0, 1):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            owner.post(body({k: owner.upload(images[k]) for k in "AB"}, 0))
            exchange(*peers)
            for i, peer in enumerate((owner, writer), 1):
                original = peer.current_list()["comment"]
                tags = re.findall(r"<img\b[^>]*>", original)
                extra = "CD"[i - 1]
                peer.replace_list(original, body({"A": tags[0], "B": tags[3], extra: peer.upload(images[extra])}, i))
            owner.replace_list('data-progress="0"', 'data-progress="30"')
            owner.replace_list('data-progress="30"', 'data-progress="60"')
            reviewer.replace_list('data-id="', 'data-done="true" data-completed-at="2026-12-12T11:00:00Z" data-id="')
            reviewer.replace_list("Review", "Independent caption")
            early, late = peers[order], peers[1-order]
            late.stop()
            early.sync()
            reviewer.sync()
            late.start()
            result = late.request("POST", SYNC)
            disputed = [conflict["field"] for conflict in result["conflicts"]]
            check(disputed == ["outstanding:review"], f"incorrect inline photo disputes: {disputed}")
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            alternatives = [conflict["base"], *[opt["value"] for opt in conflict["options"]]]
            check(all("Independent caption" in v and "Review" not in v for v in alternatives),
                  "the picture choices overwrote the independent caption")
            selected = "DC"[order]
            chosen, = [opt["value"] for opt in conflict["options"]
                       if hashlib.sha256(images[selected]).hexdigest() in opt["value"]]
            resolve_choice(reviewer, conflict, chosen)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    html = peer.current_list()["comment"]
                    for key, expected in {"first": "CD", "append": "CD", "caption": "D", "remove": "",
                                          "new-tail": "D", "new-head": "C", "separate": "CD",
                                          "append-and-remove": "C", "review": selected}.items():
                        row, = re.findall(f'<li [^>]*data-id="{key}"[^>]*>.*?</li>', html, re.S)
                        check('data-done="true"' in row and 'data-progress="60"' in row, "lost independent status")
                        tags = re.findall(r"<img\b[^>]*>", row)
                        check(len(tags) == len(expected), f"{peer.name}: incorrect photo count in {key}")
                        if key == "first" or key == "append":
                            blobs = [peer.request("GET", re.search(r"/api/v[12](/tasks/\d+/attachments/\d+)", tag)[1])
                                     for tag in tags]
                            check(set(blobs) == {images["C"], images["D"]}, f"{peer.name}: lost photo in {key}")
                        else:
                            for tag, name in zip(tags, expected):
                                peer.check_image(tag, images[name])
                        if key == "new-tail":
                            check(row.index("Updated") < row.index(tags[0]), "wrong direction for appended image")
                        if key == "new-head":
                            check(row.index(tags[0]) < row.index("After"), "wrong direction for prepended image")
                        if key == "caption":
                            check(row.index("Revised") < row.index(tags[0]) < row.index("Right"), "moved inline photo")
                        if key == "review":
                            check("Independent caption" in row and "Review" not in row, "lost caption after review")
                        if key == "remove":
                            check("Renamed" in row and "Original" not in row, "lost rename")


def test_notice_task_visibility(server):
    """Deleted and locally removed tasks must not leave active or archived dead links."""
    with clients(server, "bob", "carol") as peers:
        owner, member, observer = peers
        history = "/tasktrace/notifications/history"
        actions = "/tasktrace/team/notifications/"
        owner.post("<p>Parent update</p>")
        path = f"/tasks/{node_id(owner, 'child')}/comments"
        for body in ("Child report", "Child follow-up"):
            owner.request("POST", path, {"comment": progress(owner.name, body)})
        exchange(*peers)
        before = member.sync()["notifications"]
        parent, = [n["id"] for n in before if n["node_id"] == "root"]
        active, archived = [n["id"] for n in before if n["node_id"] == "child"]
        member.request("POST", actions + "read", {"ids": [active]})
        member.request("POST", actions + "delete", {"ids": [archived]})

        def verify(peer, visible):
            inbox = peer.sync()["notifications"]
            saved = [row["team"] for row in peer.request("GET", history)]
            expected = {parent}
            if visible:
                expected.add(active)
                if peer is observer:
                    expected.add(archived)
            check(len(inbox) == len(expected) and {n["id"] for n in inbox} == expected,
                  f"{peer.name}: wrong inbox after changing task visibility")
            check([n["id"] for n in saved] == ([archived] if visible and peer is member else []),
                  f"{peer.name}: wrong archived notices")
            for notice in inbox + saved:
                check(notice["task_id"] == node_id(peer, notice["node_id"]) and notice.get("comment_id"),
                      "restored an unavailable notification target")
                if peer is member and notice["id"] == active:
                    check(notice["read"], "restoring a task reset the read receipt")

        for actor in (member, owner):
            actor.request("DELETE", f"/tasks/{node_id(actor, 'child')}", undo=True)
            undo = actor.request("GET", "/tasktrace/undo")["id"]
            actor.sync()
            verify(member, False)
            verify(observer, actor is member)
            member.stop()
            member.start()
            verify(member, False)
            actor.request("POST", "/tasktrace/undo", {"id": undo})
            exchange(*peers)
            verify(member, True)
            verify(observer, True)


def test_notice_writes_during_downgrade(server):
    """An unrelated conflict and permission loss cannot publish withheld edits under another actor."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        owner.post(checklist(item("x", "Original")))
        exchange(*peers)
        for peer in peers:
            peer.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})
        writer.post(progress(writer.name, "Held report"))
        writer.post("<p>Held discussion</p>")
        writer.replace_list("Original", "Held item")
        owner.post("<p>Owner update</p>")
        change_access(owner, writer, "root", False)
        change_access(owner, writer, "root/outstanding/x", False)
        owner.sync()
        for _ in range(2):
            writer.sync(pending=True)
            check(not owner.sync()["notifications"], "sent an unsynchronized writer update")
            notice, = reader.sync()["notifications"]
            check(notice["actor"] == owner.name and notice.get("comment_id"), "echoed a remote comment")
        change_access(owner, writer, "root", True)
        writer.sync(pending=True)
        partial = owner.sync()["notifications"]
        check(len(partial) == 2 and all(not n.get("outstanding_id") for n in partial),
              "an item with a separate write restriction escaped")
        change_access(owner, writer, "root/outstanding/x", True)
        exchange(*peers)
        conflict = competing_titles(owner, writer)
        child = node_id(writer, "child")
        writer.request("POST", f"/tasks/{child}/comments", {"comment": progress(writer.name, "Held during review")})
        change_access(owner, writer, "child", False)
        owner.post("<p>Owner during review</p>")
        reader.post("<p>Reader during review</p>")
        writer.post("<p>Writer during review</p>")
        owner.request("POST", SYNC)
        reader.request("POST", SYNC)
        resolve_choice(writer, conflict, "Second title")
        writer.sync(pending=True)
        for peer in (owner, reader):
            check(all(n["node_id"] != "child" for n in peer.sync()["notifications"]),
                  "resolution published a held child notice")
        change_access(owner, writer, "child", True)
        exchange(*peers)
        for peer in peers:
            inbox = peer.sync()["notifications"]
            expected = [owner.name] * 2 + [writer.name] * 5 + [reader.name]
            check(sorted(n["actor"] for n in inbox) == sorted(name for name in expected if name != peer.name),
                  f"{peer.name}: stale, missing or misattributed update")
            check(all(n.get("comment_id") for n in inbox), "notice has no local target")


def test_private_move_visibility(server):
    """A new reader sees only permitted items, including a move deleted before its first sync."""
    for deny in ("child", "child/outstanding/entry", ""):
        for deleted in (False, True):
            with clients(server, "bob") as (owner, writer):
                personal = writer.task("Personal")
                writer.task_id = personal
                image = pixel((44, 46, 98))
                writer.post(checklist(item("entry", "Personal title", "Personal memo" + writer.upload(image))))
                child = node_id(writer, "child")
                transfer(writer, personal, child, confirm=True)
                writer.task_id = child
                if deleted:
                    remove_item(writer, "entry")
                # Simulate a late join before Bob first publishes. An item-specific
                # restriction can outlive the original item in the target list.
                path = owner.folder / "manifest.json"
                manifest = read_json(path)
                manifest["members"].append("carol")
                permissions = manifest["permissions"]
                if deny.endswith("/entry"):
                    permissions[deny] = [dict(row) for row in permissions["child"]]
                for key, grants in permissions.items():
                    grants.append(dict(username="carol", read=key != deny, write=False))
                write_json(path, manifest)
                writer.stop()
                writer.start()
                exchange(writer, owner)
                owner.task_id = node_id(owner, "child")
                actions = [row for row in owner.history() if 'data-item-id="entry"' in row]
                check(len(actions) == (2 if deleted else 1), "owner missing transfer history")
                check(len(task_entries(owner, owner.task_id)) == int(not deleted), "wrong owner checklist")

                reader = Peer(server, owner.root.parent, "carol")
                try:
                    reader.start()
                    reader.project = reader.request("POST", "/projects", {"title": reader.name})["id"]
                    reader.import_from(owner)
                    for attempt in range(2):
                        if attempt:
                            reader.stop()
                            reader.start()
                        result = reader.sync()
                        nodes = reader.state["bindings"][0]["node_tasks"]
                        if deny:
                            check(not any(row["node_id"] == "child" for row in result["notifications"]),
                                  "notification revealed a restricted transfer")
                            check(not any(p.is_file() and p.read_bytes() == image for p in (reader.data / "files").iterdir()),
                                  "private transfer image downloaded")
                        if deny == "child" and "child" not in nodes:
                            continue
                        reader.task_id = nodes["child"]
                        try:
                            task = reader.request("GET", f"/tasks/{reader.task_id}")
                        except AssertionError as exc:
                            if deny == "child" and ("HTTP 403" in str(exc) or "HTTP 404" in str(exc)):
                                continue
                            raise
                        history = reader.history()
                        if deny:
                            check(not any("Personal title" in row or "Personal memo" in row or
                                          'data-item-id="entry"' in row for row in history), "private activity visible")
                            check(not task.get("attachments"), "restricted transfer attachment visible")
                        else:
                            actions = [row for row in history if 'data-item-id="entry"' in row]
                            check(len(actions) == (2 if deleted else 1), "authorized reader lost transfer activity")
                            check(len(task_entries(reader, reader.task_id)) == int(not deleted), "wrong visible checklist")
                            check(task.get("attachments"), "authorized transfer image missing")
                finally:
                    reader.stop()


def test_partial_order_grants(server):
    """Releasing part of a delayed block must preserve its intended internal order."""
    for moves, grant, expected, early in (
        (("ad", "bd"), "ab", "cabdef", False),
        (("db", "eb"), "ed", "adebcf", False),
        (("ae", "be", "ce"), "bac", "dabcef", False),
        (("fa", "ea", "da"), "def", "fedabc", False),
        (("ad", "bd"), "ab", "cabdef", True),
        (("ae", "ba"), "ba", "cdbaef", True),
    ):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(k, "part-" + k) for k in "abcdef")))
            exchange(*peers)
            for key, target in moves:
                reorder_item(writer, key, target)
            verify_item_order(writer, expected)
            pending = grant[1:] if early else grant
            for key in pending:
                change_access(owner, writer, "root/outstanding/" + key, False)
            other.replace_list("part-c", "Independent edit")
            other.sync()
            writer.sync(pending=True)
            owner.sync()
            if not early:
                verify_item_order(owner, "abcdef")
            for i, key in enumerate(pending):
                writer.stop()
                change_access(owner, writer, "root/outstanding/" + key, True)
                writer.start()
                writer.sync(pending=i + 1 < len(pending))
                owner.sync()
                other.sync()
                # An interim grant cannot publish any still-restricted drag.
                held = pending[i + 1:]
                stable = set("abcdef") - set(grant) | set(held)
                actual = re.findall(r'data-id="([^"]+)"', owner.current_list()["comment"])
                check([v for v in actual if v in stable] == sorted(stable), "early publication")
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, expected)
                check("Independent edit" in peer.current_list()["comment"], "order reverted another edit")
            reorder_item(owner, "f", "b")
            edited = owner.current_list()["comment"]
            exchange(*peers)
            for peer in peers:
                verify_item_order(peer, re.findall(r'data-id="([^"]+)"', edited))


def test_pending_order_lost_neighbor(server):
    """Use the surviving visible neighbors when another member removes the original destination."""
    for mode, expected in (("delete", "badef"), ("both", "baef"), ("hidden", "bacdef"), ("removed", "bcdef")):
        with clients(server, "bob") as (owner, writer):
            owner.post(checklist(*(item(k, "part-" + k) for k in "abcdef")))
            exchange(owner, writer)
            reorder_item(writer, "a", "d")
            change_access(owner, writer, "root/outstanding/a", False)
            writer.sync(pending=True)
            if mode == "hidden":
                change_access(owner, writer, "root/outstanding/c", False, readable=False)
            else:
                remove_item(owner, "a" if mode == "removed" else "c")
                if mode == "both":
                    remove_item(owner, "d")
            owner.sync()
            writer.sync(pending=mode != "removed")
            writer.stop()
            if mode != "removed":
                change_access(owner, writer, "root/outstanding/a", True)
            writer.start()
            exchange(owner, writer)
            verify_item_order(owner, expected)
            if mode == "hidden":
                verify_item_order(writer, "badef")
                change_access(owner, writer, "root/outstanding/c", True)
                exchange(owner, writer)
            verify_item_order(writer, expected)


def test_destination_order_during_transfer(server):
    """An offline edit and destination reorder must survive the move, in either publication order."""
    for move_first in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, sorter = peers
            owner.post(checklist(item("entry", "Heading", "Before"), item("stay", "Keep")))
            owner.task_id = node_id(owner, "child")
            owner.post(checklist(item("a", "Neighbor"), item("b", "Other"), item("c", "Tail")))
            owner.task_id = node_id(owner, "root")
            exchange(*peers)
            photo = pixel((81, 62, 19))
            writer.replace_list("Before", "After" + writer.upload(photo))
            writer.replace_list('data-id="entry"', 'data-done="true" data-id="entry"')
            writer.stop()
            transfer(owner, owner.task_id, node_id(owner, "child"))
            sorter.task_id = node_id(sorter, "child")
            reorder_item(sorter, "c", "a")
            sorter.replace_list("Other", "Edited neighbor")
            sorter.sync()
            if move_first:
                owner.sync()
            writer.start()
            writer.sync()
            if not move_first:
                owner.sync()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check(not task_entries(peer, node_id(peer, "root")), "offline change recreated a source row")
                    peer.task_id = node_id(peer, "child")
                    entry, = task_entries(peer, peer.task_id)
                    check("After" in entry and 'data-done="true"' in entry, "lost offline edit")
                    peer.check_image(entry, photo)
                    text = peer.current_list()["comment"]
                    check(text.index("Tail") < text.index("Neighbor") < text.index("Edited neighbor"), "lost destination order")


def test_notice_visible_bulk_actions(server):
    """Bulk read and clear apply only to visible events, even after restoring access in stages."""
    with clients(server, "bob", "carol") as peers:
        owner, member, reader = peers
        actions = "/tasktrace/team/notifications/"
        history = "/tasktrace/notifications/history"
        owner.post(checklist(item("x", "Hidden issue"), item("y", "Public issue")))
        owner.post(progress(owner.name, "Parent report"))
        child = f"/tasks/{node_id(owner, 'child')}/comments"
        owner.request("POST", child, {"comment": progress(owner.name, "Child report")})
        owner.request("POST", child, {"comment": "<p>Child discussion</p>"})
        exchange(*peers)
        original = member.sync()["notifications"]
        hidden_item, = [n["id"] for n in original if n.get("outstanding_id") == "x"]
        hidden_child = {n["id"] for n in original if n["node_id"] == "child"}
        visible = {n["id"] for n in original} - hidden_child - {hidden_item}
        check(len(hidden_child) == 2 and len(visible) == 2, "incomplete pre-revocation inbox")

        for peer, action in ((member, "read"), (reader, "delete")):
            for key in ("root/outstanding/x", "child"):
                change_access(owner, peer, key, False, readable=False)
            check({n["id"] for n in peer.sync()["notifications"]} == visible, "private notice exposed")
            peer.request("POST", actions + action, {"ids": []})
            if peer is reader:
                # Clearing again with only hidden events must be a no-op.
                peer.request("POST", actions + action, {"ids": []})
            peer.stop()
        owner.post("<p>During outage</p>")
        owner.sync()
        for peer in (member, reader):
            peer.start()
            current = peer.sync()["notifications"]
            late, = [n["id"] for n in current if n["id"] not in visible]
            restored = {late}
            for key, ids in (("root/outstanding/x", {hidden_item}), ("child", hidden_child)):
                change_access(owner, peer, key, True)
                restored.update(ids)
                for _ in range(2):
                    inbox = peer.sync()["notifications"]
                    archived = [row["team"] for row in peer.request("GET", history)]
                    check({n["id"] for n in inbox if not n.get("read")} == restored,
                          f"{peer.name}: bulk action affected hidden or later arrivals")
                    check({n["id"] for n in inbox if n.get("read")} == (visible if peer is member else set()),
                          f"{peer.name}: wrong read receipts")
                    check({n["id"] for n in archived} == (visible if peer is reader else set()),
                          f"{peer.name}: wrong archived events")
                    check(len(inbox) + len(archived) == len(visible) + len(restored)
                          and all(n.get("comment_id") for n in inbox + archived),
                          "restored an incorrect or duplicate notification target")


def test_notice_live_history_access(server):
    """Read current permissions even when opening history before the next sync."""
    with clients(server, "bob") as (owner, member):
        actions = "/tasktrace/team/notifications/"
        history = "/tasktrace/notifications/history"
        owner.post(checklist(item("x", "Private"), item("y", "Public")))
        owner.post(progress(owner.name, "Visible report"))
        child = f"/tasks/{node_id(owner, 'child')}/comments"
        owner.request("POST", child, {"comment": progress(owner.name, "Private report")})
        exchange(owner, member)
        files = {p: read_json(p) for p in (owner.folder / "notifications" / member.name).glob("*.json")}
        before = member.sync()["notifications"]
        visible = {n["id"] for n in before if n["node_id"] == "root" and n.get("outstanding_id") != "x"}
        targets = ("child", "root/outstanding/x")
        for key in targets:
            change_access(owner, member, key, False, readable=False)
        # Nothing has synchronized since the revocation. A stale status must not mark unseen rows read.
        stale = [n["id"] for n in before]
        result = member.request("POST", actions + "read", {"ids": stale})
        check({n["id"] for n in result["notifications"] if n["read"]} == visible, "used stale task access")
        member.request("POST", actions + "delete", {"ids": stale})
        for key in targets:
            change_access(owner, member, key, True)
        inbox = member.sync()["notifications"]
        check(len(inbox) == 2 and all(not n["read"] for n in inbox), "read hidden notifications")
        member.request("POST", actions + "delete", {"ids": [n["id"] for n in inbox]})
        check(len(member.request("GET", history)) == 4, "missing archived updates")
        for key in targets:
            change_access(owner, member, key, False, readable=False)
        check({row["team"]["id"] for row in member.request("GET", history)} == visible,
              "history exposed a revoked task or item before the next poll")
        for key in targets:
            change_access(owner, member, key, True)
        check(len(member.request("GET", history)) == 4, "old permission cache hid restored history")
        manifest = owner.folder / "manifest.json"
        original = read_json(manifest)
        write_json(manifest, dict(original, members=[owner.name]))
        check(not member.request("GET", history), "removed member retained live history access")
        write_json(manifest, original)
        member.request("PUT", "/tasktrace/notifications/settings", {"max_entries": 1})
        member.stop()
        for path, notice in files.items():
            write_json(path, notice)
        member.start()
        check(not member.sync()["notifications"] and len(member.request("GET", history)) == 1,
              "replayed files revived cleared events after trimming history")


def test_notice_legacy_bulk_scope(server):
    """A legacy notice ID in two shares must not acknowledge a hidden copy in the other share."""
    for explicit in (False, True):
        with clients(server, "bob") as (owner, member):
            _, received, folder = add_other_share(owner, member)
            old = str(uuid.uuid4())
            for container, node in ((owner.folder, "child"), (folder, "root")):
                inbox = container / "notifications" / member.name
                inbox.mkdir(parents=True, exist_ok=True)
                write_json(inbox / (old + ".json"), dict(id=old, node_id=node, actor=owner.name, task_title="Legacy"))
            actions = "/tasktrace/team/notifications/"
            requested = [old] if explicit else []
            for action in ("read", "delete"):
                change_access(owner, member, "child", False, readable=False)
                visible, = member.request("POST", SYNC)["notifications"]
                check(visible["task_id"] == received, "wrong legacy target")
                member.request("POST", actions + action, {"ids": requested})
                change_access(owner, member, "child", True)
                inbox = member.request("POST", SYNC)["notifications"]
                child, = [n for n in inbox if n["node_id"] == "child"]
                check(not child.get("read"), "legacy action reached hidden share")
                check(len(inbox) == (2 if action == "read" else 1), "incorrect legacy notification count")
            archived, = member.request("GET", "/tasktrace/notifications/history")
            check(archived["team"]["task_id"] == received, "archived wrong legacy target")


def verify_notice_alternate_route(owner, member, folder, event, sync):
    """After archiving via a parent link, switching back to the child must still resolve the history."""
    from types import SimpleNamespace

    parent = SimpleNamespace(folder=folder)
    history = "/tasktrace/notifications/history"
    change_access(parent, member, "inner", False, readable=False)
    check(not sync(member)["notifications"], "switching links recreated an unread event")
    archived, = member.request("GET", history)
    target = archived["team"]
    check(target["share_id"] == owner.share and target["id"] == event and target.get("comment_id"),
          "restored child link did not resolve the archived update")
    change_access(owner, member, "child", False, readable=False)
    check(not member.request("GET", history), "history remained visible after revoking both links")
    change_access(owner, member, "child", True)
    change_access(parent, member, "inner", True)
    check(not sync(member)["notifications"], "restoring both links replayed a dismissed event")
    check(len(member.request("GET", history)) == 1, "restoring both links duplicated history")


def test_notice_concurrent_actions(server):
    """A notification arriving during a stale read/clear action remains unread."""
    with clients(server, "bob") as (owner, member):
        actions = "/tasktrace/team/notifications/"
        history = "/tasktrace/notifications/history"
        for attempt in range(4):
            owner.post(f"<p>Mark {attempt}</p>")
            owner.post(f"<p>Archive {attempt}</p>")
            exchange(owner, member)
            inbox = member.sync()["notifications"]
            first, second = [n["id"] for n in inbox if not n.get("read")]
            owner.post(progress(owner.name, f"New report {attempt}"))
            gate = threading.Barrier(3)

            def deliver(action):
                gate.wait(timeout=10)
                if action == "send":
                    owner.sync()
                else:
                    ids = [first] if action == "read" else [second]
                    result = member.request("POST", actions + action, {"ids": ids})
                    check(result["username"] == member.name and len(result["bindings"]) == 1,
                          "action returned a partial collaboration status")

            with ThreadPoolExecutor(max_workers=3) as pool:
                list(pool.map(deliver, ("read", "delete", "send")))
            member.stop()
            member.start()
            inbox = member.sync()["notifications"]
            late, = [n["id"] for n in inbox if not n.get("read")]
            check(late not in (first, second), "a new arrival was acknowledged by an unrelated action")
            check(any(n["id"] == first and n["read"] for n in inbox), "lost simultaneous read")
            saved = member.request("GET", history)
            check(len(saved) == attempt + 1 and any(r["team"]["id"] == second for r in saved),
                  "lost or duplicated simultaneous archive")
            member.request("POST", actions + "read", {"ids": [late]})


def test_uneven_offline_progress(server):
    """Two stale branches meet a writer who saved multiple times since the last exchange."""
    with clients(server, "bob", "carol", "diana") as peers:
        owner, writer, editor, offline = peers

        def save(peer, key, parents, words, undo=False):
            prior = []
            for row in peer.rows():
                tag = re.search(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->", row["comment"])
                stable = json.loads(base64.urlsafe_b64decode(tag[1] + "==="))["id"]
                if stable in parents:
                    created = datetime.fromisoformat(row["created"].replace("Z", "+00:00")).timestamp()
                    prior.append((int(created * 1000), stable, row["comment"]))
            previous = max(prior)[2] if prior else ""
            meta = {"id": key, "author": writer.name, "editor": peer.name}
            marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{",".join(parents)}">每日进展 · 2026-12-16</h3>'
            body = "".join(f"<p>{word}</p>" for word in words.split())
            peer.request("POST", peer.comments, {"comment": f"{heading}{body}<!--tasktrace-team:{marker}-->"},
                         previous=previous, undo=undo)

        def verify(expected, count):
            for peer in peers:
                md = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
                actual = re.findall(r"[ABCD]\d+", md)
                check(actual == expected.split(), f"{peer.name}: stale branch in progress {actual}")
                check(len(peer.rows()) == count, f"{peer.name}: a revision was lost or duplicated")

        save(writer, "base", [], "A0 B0 C0 D0")
        exchange(*peers)
        save(writer, "s", ["base"], "A1 B0 C0 D0")
        exchange(owner, writer, editor)
        save(writer, "t", ["s", "base"], "A2 B0 C0 D0")
        exchange(writer, editor)
        save(writer, "temp", ["t", "s", "base"], "A3 B0 C0 D0")
        save(writer, "x", ["temp", "base", "s", "t"], "A4 B0 C0 D0")
        save(editor, "y", ["t", "base", "s"], "A2 B0 C0 D1")
        save(owner, "u", ["base", "s"], "A1 B1 C0 D0")
        save(offline, "v", ["base"], "A0 B0 C1 D0")
        exchange(*peers)
        verify("A4 B1 C1 D1", 8)
        offline.stop()
        offline.start()
        exchange(*reversed(peers))
        verify("A4 B1 C1 D1", 8)
        save(owner, "followup", ["x", "y", "u", "v", "temp", "t", "s", "base"], "A5 B1 C1 D1", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        verify("A5 B1 C1 D1", 9)
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        verify("A4 B1 C1 D1", 8)


def test_note_undo_after_review(server):
    """A losing device can add a fresh picture, then another writer can undo only their own."""
    pictures = {k: pixel((100 + n * 23, 55, 44)) for n, k in enumerate("ABCD")}
    for selected, at_start in (("A", False), ("B", True)):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, writer, third, reviewer = peers
            owner.post(checklist(item("entry", "Heading", "Memo"), item("keep", "Neighbor")))
            exchange(*peers)
            owner.replace_list("Memo", "Left" + owner.upload(pictures["A"]))
            writer.replace_list("Memo", "Right" + writer.upload(pictures["B"]))
            third.replace_list("Memo", "Memo" + third.upload(pictures["C"]), undo=True)
            step = third.request("GET", "/tasktrace/undo")["id"]
            owner.sync()
            writer.sync(conflicts=1)
            third.sync(conflicts=1)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            caption, late = ("Left", writer) if selected == "A" else ("Right", owner)
            choice, = [opt["value"] for opt in conflict["options"] if caption in opt["value"]]
            resolve_choice(reviewer, conflict, choice)

            # This device has not received the decision and still displays
            # its own rejected caption and photo. Only D is a new change.
            old, = re.findall(r"<img\b[^>]*>", late.current_list()["comment"])
            extra = late.upload(pictures["D"])
            late.replace_list(old, extra + old if at_start else old + extra)
            late.sync()

            def verify(expected):
                for peer in peers:
                    html = peer.current_list()["comment"]
                    check(caption in html and "Neighbor" in html, f"{peer.name}: lost caption or sibling")
                    paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", html)
                    check([peer.request("GET", path) for path in paths] == [pictures[k] for k in expected],
                          f"{peer.name}: expected pictures in order {expected}")

            exchange(*peers)
            verify("D" + selected + "C" if at_start else selected + "CD")
            third.request("POST", "/tasktrace/undo", {"id": step})
            third.stop()
            third.start()
            for _ in range(2):
                exchange(*peers)
                verify("D" + selected if at_start else selected + "D")


def test_daily_revision_partial_undo(server):
    """Restoring only the historical row must not undo another writer's later deletion."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers

        def find(peer, key):
            row, = [r for r in peer.rows() if f"</h3><p>{key}</p>" in r["comment"]]
            return row

        def save(peer, day, key, parent="", ancestors="", extra="", undo=False, author=None):
            meta = {"id": key, "author": author or writer.name, "editor": peer.name}
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            attr = f' data-tasktrace-team-merged="{ancestors or parent}"' if parent else ""
            body = f'<h3{attr}>每日进展 · 2026-12-{day}</h3><p>{key}</p>{extra}<!--tasktrace-team:{tag}-->'
            previous = find(peer, parent)["comment"] if parent else ""
            return peer.request("POST", peer.comments, {"comment": body}, previous=previous, undo=undo)

        def remove(peer, key):
            row = find(peer, key)
            peer.request("DELETE", f'{peer.comments}/{row["id"]}', previous=row["comment"], undo=True)

        def undo(peer, code=None):
            step = peer.request("GET", "/tasktrace/undo")["id"]
            return peer.request("POST", "/tasktrace/undo", {"id": step}, status=code)

        def markdown(peer):
            return peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]

        save(writer, 10, "PartialBase")
        save(writer, 11, "LegacyBase")
        save(reader, 10, "DifferentAuthor", author=reader.name)
        save(writer, 12, "SingleRecord")
        exchange(*peers)
        save(writer, 10, "PartialLatest", "PartialBase", "PartialBase,tasktrace-empty-day-v1")
        save(writer, 11, "LegacyMiddle", "LegacyBase")
        save(writer, 11, "LegacyLatest", "LegacyMiddle")
        exchange(*peers)
        remove(owner, "PartialBase")
        remove(owner, "LegacyMiddle")
        remove(owner, "SingleRecord")
        exchange(*peers)
        remove(writer, "PartialLatest")
        remove(writer, "LegacyLatest")
        exchange(*peers)
        for _ in range(3):
            undo(owner)
        exchange(*peers)
        reader.stop()
        reader.start()
        exchange(*reversed(peers))
        history = ("PartialBase", "LegacyMiddle", "LegacyBase")
        for peer in peers:
            text = markdown(peer)
            check(all(find(peer, key).get("progress_archived") and key not in text for key in history),
                  f"{peer.name}: undoing history restored current progress")
            check(text.count("SingleRecord") == text.count("DifferentAuthor") == 1, "unrelated progress hidden")
        undo(writer)
        undo(writer)
        exchange(*peers)
        for peer in peers:
            text = markdown(peer)
            check(all(not find(peer, key).get("progress_archived") and key not in text for key in history),
                  f"{peer.name}: active ancestry not recovered")
            check(text.count("PartialLatest") == text.count("LegacyLatest") == 1, "latest not restored")

        # A modern successor already includes the earlier base. A legacy edit
        # needs the middle row to prevent the base from becoming current too.
        picture = pixel((23, 154, 162))
        save(writer, 13, "EditBase")
        save(writer, 14, "SafeBase")
        save(writer, 13, "EditMiddle", "EditBase", extra=writer.upload(picture), undo=True)
        save(writer, 14, "SafeMiddle", "SafeBase", undo=True)
        exchange(*peers)
        save(reader, 13, "EditSuccessor", "EditMiddle")
        save(reader, 14, "SafeSuccessor", "SafeMiddle", "SafeBase,SafeMiddle,tasktrace-empty-day-v1")
        exchange(*peers)
        undo(writer)
        exchange(*peers)
        before = {peer.name: peer.history() for peer in peers}
        undo(writer, 409)
        exchange(*peers)
        for peer in peers:
            text = markdown(peer)
            check(peer.history() == before[peer.name], f"{peer.name}: rejected undo changed history")
            check("EditBase" not in text and "SafeBase" not in text and not any("<p>SafeMiddle</p>" in h for h in peer.history()),
                  f"{peer.name}: incorrect visible history after middle undo")
            check(text.count("EditSuccessor") == text.count("SafeSuccessor") == 1, "lost subsequent edit")
            peer.check_image(find(peer, "EditMiddle")["comment"], picture)

        # A snapshot on another date only needs its frozen quote, never a
        # live predecessor in the revision graph of the edited day.
        save(writer, 15, "QuotePrevious")
        save(writer, 15, "QuoteSource", "QuotePrevious", extra=writer.upload(picture), undo=True)
        exchange(*peers)
        row = find(reader, "QuoteSource")
        key = row["id"]
        src, = re.findall("<img .*?>", row["comment"])
        quote = (f'<blockquote data-tasktrace-reference="1" data-reference-id="r{"f" * 32}" '
                 f'data-task-id="{reader.task_id}" data-date="2026-12-15" data-comment-ids="{key}">'
                 f'<p><strong>引用 2026-12-15 的进展</strong> <a href="/tasks/{reader.task_id}#comment-{key}">'
                 f'查看原记录</a></p><div data-tasktrace-reference-content="1"><p>QuoteSource</p><p>{src}</p></div></blockquote>')
        save(reader, 16, "QuoteFollowup", extra=quote, author=reader.name)
        exchange(*peers)
        undo(writer)
        exchange(*peers)
        for peer in peers:
            body = find(peer, "QuoteFollowup")["comment"]
            check('data-tasktrace-source-missing="1"' in body and 'data-comment-ids=""' in body,
                  f"{peer.name}: stale link after undo")
            check("QuoteSource" in body and "QuotePrevious" in markdown(peer), "lost snapshot or preceding version")
            check(not any("</h3><p>QuoteSource</p>" in h for h in peer.history()), "undone revision resurrected")
            peer.check_image(body, picture)


def test_note_lost_picture_gap(server):
    """After replacing every photo, an insertion between old photos needs review."""
    pictures = {k: pixel((22, 30 + n * 23, 85)) for n, k in enumerate("ABCDX")}
    hashes = {hashlib.sha256(data).hexdigest(): k for k, data in pictures.items()}

    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        old = owner.upload(pictures["B"]) + owner.upload(pictures["X"])
        owner.post(checklist(item("entry", "Heading", "Memo" + old)))
        exchange(*peers)
        for peer in (owner, writer):
            first, last = re.findall(r"<img\b[^>]*>", peer.current_list()["comment"])
            if peer is owner:
                update = peer.upload(pictures["A"]) + peer.upload(pictures["C"])
            else:
                update = first + peer.upload(pictures["D"]) + last
            peer.replace_list(first + last, update)

        owner.sync()
        writer.sync(conflicts=1)
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        choices = {}
        for option in conflict["options"]:
            keys = re.findall(r"tasktrace-team-attachment:([a-f0-9]{64})", option["value"])
            choices["".join(hashes[key] for key in keys)] = option["value"]
        check(set(choices) == {"AC", "BDX"}, f"unexpected photo choices {list(choices)}")
        resolve_choice(reviewer, conflict, choices["BDX"])
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", html)
            check("Memo" in html and [peer.request("GET", path) for path in paths] == [pictures[k] for k in "BDX"],
                  f"{peer.name}: lost the selected photo order or caption")


def test_undo_reconnected_progress(server):
    """A restored copy has a new local ID, but only the identical version may be undone."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers

        def row(peer, word):
            result, = [r for r in peer.rows() if f"<p>{word}</p>" in r["comment"]]
            return result

        def remove_and_restore(word):
            original = row(owner, word)
            owner.request("DELETE", f'{owner.comments}/{original["id"]}', previous=original["comment"], undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            exchange(*peers)
            owner.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)

        def save(day, word, photo=""):
            data = {"id": word, "author": writer.name, "editor": writer.name}
            marker = base64.urlsafe_b64encode(json.dumps(data).encode()).decode().rstrip("=")
            html = f'<h3>每日进展 · 2026-12-{day}</h3><p>{word}</p>{photo}<!--tasktrace-team:{marker}-->'
            writer.request("POST", writer.comments, {"comment": html}, undo=True)
            exchange(*peers)
            return writer.request("GET", "/tasktrace/undo")["id"]

        picture = pixel((30, 70, 150))
        step = save(10, "ReconnectFirst", writer.upload(picture))
        previous = row(writer, "ReconnectFirst")["id"]
        remove_and_restore("ReconnectFirst")
        restored = row(writer, "ReconnectFirst")
        check(restored["id"] != previous, "the fixture did not recreate the local row")
        writer.check_image(restored["comment"], picture)
        writer.stop()
        writer.start()
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*reversed(peers))
        for peer in peers:
            check(not any("ReconnectFirst" in body for body in peer.history()), "undone progress came back")

        step = save(11, "ReconnectSecond")
        remove_and_restore("ReconnectSecond")
        original = row(owner, "ReconnectSecond")
        replacement = original["comment"].replace("<p>ReconnectSecond</p>", "<p>CorrectedText</p>")
        owner.request("PUT", f'{owner.comments}/{original["id"]}', {"comment": replacement}, previous=original["comment"])
        exchange(*peers)
        writer.request("POST", "/tasktrace/undo", {"id": step}, status=409)
        exchange(*peers)
        for peer in peers:
            row(peer, "CorrectedText")
            check(not any("ReconnectSecond</p>" in body for body in peer.history()), "undo clobbered a correction")


def test_superseded_progress_replay(server):
    """Only a revision still contributing to the shared day can acknowledge a lost reply."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers

        def submit(peer, key, text, parents="", previous="", status=201, editor=None):
            meta = dict(id=key, author=writer.name, editor=editor or peer.name)
            tag = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parents}">每日进展 · 2026-12-17</h3>'
            html = f"{heading}<p>{text}</p><!--tasktrace-team:{tag}-->"
            result = peer.request("POST", peer.comments, {"comment": html},
                                  previous=previous, status=status, undo=True)
            if status == 409:
                check(result["code"] == 4098, "wrong conflict type for an obsolete revision")
            return result

        def undo_id(peer):
            return peer.request("GET", "/tasktrace/undo")["id"]

        first = submit(writer, "initial", "Initial report")
        first_step = undo_id(writer)
        check(submit(writer, "initial", "Initial report")["id"] == first["id"], "duplicate first save")
        submit(writer, "initial", "Different body", status=409)
        submit(writer, "initial", "Initial report", status=409, editor=owner.name)
        check(undo_id(writer) == first_step, "retry or collision added an undo entry")
        exchange(*peers)

        edits = []
        for peer in (owner, writer):
            label = f"Draft from {peer.name}"
            key = f"edit-{peer.name}"
            prior, = peer.history()
            saved = submit(peer, key, label, "initial", prior)
            edits.append((peer, key, label, prior, saved["id"], undo_id(peer)))
        exchange(*peers)
        submit(writer, "initial", "Initial report", status=409)
        for peer, key, label, prior, row_id, step in edits:
            replay = submit(peer, key, label, "initial", prior)
            check(replay["id"] == row_id and undo_id(peer) == step, "live sibling lost idempotency")

        def order(pair):
            row, key = pair
            created = datetime.fromisoformat(row["created"].replace("Z", "+00:00")).timestamp()
            return created, key

        # Derive the digest target from the reviewer's local history, including
        # the shared ID tie breaker when SQLite timestamps share one second.
        branches = [(row, key) for row in reviewer.rows() for _, key, label, *_ in edits
                    if f"<p>{label}</p>" in row["comment"]]
        previous = max(branches, key=order)[0]["comment"]
        merged = submit(reviewer, "merged", "Final report", "initial,edit-alice,edit-bob", previous)
        exchange(*peers)
        writer.stop()
        writer.start()
        for peer, key, label, prior, _, step in edits:
            submit(peer, key, label, "initial", prior, status=409)
            submit(peer, key, label, "initial", None, status=409)
            check(undo_id(peer) == step, "superseded retry changed undo history")
        receipt = submit(reviewer, "merged", "Final report", "initial,edit-alice,edit-bob", previous)
        check(receipt["id"] == merged["id"], "lost acknowledgement of the current revision")
        exchange(*reversed(peers))
        for peer in peers:
            text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(len(peer.rows()) == 4 and text.count("Final report") == 1
                  and "Initial report" not in text and "Draft from" not in text,
                  f"{peer.name}: obsolete retry changed shared progress")


def test_shared_item_reminder_edits(server):
    """Equivalent weekly rules, independent changes and explicit decisions across restarts."""
    import html

    due = "2030-01-07T01:00:00.000Z"
    weekly = dict(weekdays=[1, 3, 5], startDate="2030-01-07", endDate="2030-03-31", time="09:00")
    equivalent = dict(time="09:00", weekdays=[5, 1, 3], endDate="2030-03-31",
                      startDate="2030-01-07", times={"5": "09:00"})

    def schedule(rule, stamp=due):
        return f' data-reminder="{stamp}" data-reminder-repeat="{html.escape(json.dumps(rule))}"'

    def change(peer, value, before, after, *, undo=False):
        old = peer.current_list()["comment"]
        row = re.sub(' data-reminder(?:-repeat)?="[^"]*"', "", old)
        row = row.replace('data-id="entry"', 'data-id="entry"' + value)
        peer.replace_list(old, row.replace(before, after), undo=undo)

    def read(row):
        value = re.search(' data-reminder-repeat="([^"]*)"', row)
        return json.loads(html.unescape(value[1])) if value else None

    for mode in ("equivalent", "clear", "days", "first", "review", "clear_vs_edit"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            initial = "" if mode == "equivalent" else schedule(weekly)
            entry = item("entry", "Heading", "Note").replace('data-id="entry"', 'data-id="entry"' + initial)
            owner.post(checklist(entry, item("keep", "Neighbor")))
            exchange(*peers)
            left = schedule(dict(weekly, times={"3": "10:00"}))
            right = schedule(dict(weekly, times={"5": "11:00"}))
            expected = dict(weekly, times={"3": "10:00", "5": "11:00"})
            if mode in ("equivalent", "clear"):
                left = schedule(weekly) if mode == "equivalent" else ""
                right = schedule(equivalent, "2030-01-07T09:00:00+08:00")
                expected = weekly if left else None
            if mode == "first":
                left = schedule(dict(weekly, times={"1": "10:00"}), "2030-01-07T02:00:00Z")
                expected = dict(weekly, times={"1": "10:00", "5": "11:00"})
            if mode == "review":
                right = schedule(dict(weekly, times={"3": "11:00"}))
                expected = dict(weekly, times={"3": "11:00", "5": "15:00"})
            if mode == "clear_vs_edit":
                right, expected = "", None
            change(owner, left, "Heading", "Edited", undo=mode == "days")
            change(writer, right, "Note", "Updated")
            if mode == "days":
                step = owner.request("GET", "/tasktrace/undo")["id"]
            if mode in ("review", "clear_vs_edit"):
                owner.sync()
                writer.sync(conflicts=1)
                conflict, = reviewer.sync(conflicts=1)["conflicts"]
                selected, = [o["value"] for o in conflict["options"] if o["author"] == writer.name]
                if mode == "review":
                    change(owner, schedule(dict(weekly, times={"3": "10:00", "5": "15:00"})), "Edited", "Edited")
                    owner.sync(conflicts=1)
                resolve_choice(reviewer, conflict, selected)
            else:
                first, second = (writer, owner) if mode == "first" else (owner, writer)
                first.sync()
                second.sync()
            for round_id in range(2):
                if round_id:
                    reviewer.stop()
                    reviewer.start()
                exchange(*peers)
                for peer in peers:
                    row = peer.current_list()["comment"]
                    check(all(row.count(v) == 1 for v in ("Edited", "Updated", "Neighbor")),
                          f"{mode} {peer.name}: lost independent text or duplicated rows")
                    check(read(row) == expected, f"{mode} {peer.name}: wrong weekly rule {read(row)}")
                    if mode == "first":
                        check("T02:00:00" in row, "first occurrence detached from weekday")
                    if not expected:
                        check("data-reminder" not in row, "cleared reminder returned")
            if mode == "days":
                owner.request("POST", "/tasktrace/undo", {"id": step})
                exchange(*peers)
                for peer in peers:
                    row = peer.current_list()["comment"]
                    check(read(row) == dict(weekly, times={"5": "11:00"}) and "Updated" in row and "Heading" in row,
                          f"{peer.name}: undo lost the peer's weekday change or note")


def test_legacy_missing_item_baseline(server):
    """Dropping a previously synchronized baseline must not republish yesterday's fields."""
    for partial in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, legacy, reviewer = peers
            old = ' data-reminder="2030-01-07T01:00:00Z"'
            new = ' data-reminder="2030-01-07T03:00:00Z"'
            owner.post(checklist(item("entry", "Original", "Memo").replace('data-id="entry"', 'data-id="entry"' + old)))
            exchange(*peers)
            path = owner.folder / "actors" / legacy.name / (legacy.state["device_id"] + ".json")
            snapshot = read_json(path)
            owner.replace_list(old, new)
            owner.replace_list("Memo", "Edited note")
            change_task(owner, title="Revised")
            owner.sync()
            if partial:
                del snapshot["base"]["root"]
            else:
                del snapshot["base"]
            write_json(path, snapshot)
            for peer in (reviewer, owner, reviewer):
                peer.sync()
                row = peer.current_list()["comment"]
                check(new in row and "Edited note" in row, "replayed legacy snapshot replaced an accepted edit")
                check_task(peer, title="Revised")
            exchange(*peers)
            check(new in legacy.current_list()["comment"], "legacy reconnect restored a stale reminder")


def test_unverified_legacy_edits(server):
    """No receipt matches a new baseless edit. Preserve both versions for review."""
    with clients(server, "bob", "carol") as peers:
        owner, legacy, reviewer = peers
        old = ' data-reminder="2030-01-07T01:00:00Z"'
        new = ' data-reminder="2030-01-07T03:00:00Z"'
        owner.post(checklist(item("entry", "Original", "Memo").replace('data-id="entry"', 'data-id="entry"' + old)))
        exchange(*peers)
        path = owner.folder / "actors" / legacy.name / (legacy.state["device_id"] + ".json")
        snapshot = read_json(path)
        del snapshot["base"]["root"]
        current = next(t for t in snapshot["tasks"] if t["node_id"] == "root")
        current["outstanding"] = current["outstanding"].replace(old, new)
        write_json(path, snapshot)
        reviewer.replace_list("Memo", "New memo")
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        values = [o["value"] for o in conflict["options"]]
        check(len(values) == 2 and all("New memo" in v for v in values),
              "independent memo lost or legacy edit silently accepted")
        chosen, = [v for v in values if new in v]
        check(any(old in v for v in values), "missing the current reminder")
        resolve_choice(reviewer, conflict, chosen)
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                row = peer.current_list()["comment"]
                check(new in row and "New memo" in row, "unverified reminder decision reverted")


def test_legacy_checklist_rows(server):
    """Nested bullets stay inside rich notes. Legacy IDs survive subsequent edits."""
    from html import escape
    from xml.etree import ElementTree

    with clients(server, "bob") as peers:
        owner, writer = peers
        rule = dict(weekdays=[1, 3], startDate="2030-01-01", endDate="2030-12-31",
                    time="09:00", times={"1": "10:30"})
        stamp = "2030-01-02T01:00:00Z"
        attrs = f'data-reminder="{stamp}" data-reminder-repeat="{escape(json.dumps(rule))}"'
        nested = ('<aside data-tasktrace-outstanding-note="true" hidden><p>Memo</p><ul>'
                  '<li data-id="entry" data-priority="1">Nested</li><li data-id="bullet">Bullet</li></ul></aside>')
        owner.post(checklist(
            f'<li data-priority="4" {attrs}>Unnamed</li>',
            item("item-0", "Named"),
            f'<li data-id="entry" data-priority="3" {attrs}>Original{nested}</li>',
            item("entry", "Duplicate"),
            '<li data-id="">Empty ID</li>',
        ))

        def verify(legacy, heading, memo):
            for peer in peers:
                body = peer.current_list()["comment"]
                rows = ElementTree.fromstring(f"<div>{body}</div>").findall("./ul/li")
                ids = [row.get("data-id") for row in rows]
                check(ids == ["item-0-1", "item-0", "entry", "item-3", "item-4"],
                      f"{peer.name}: lost row, unstable ID or promoted a nested bullet: {ids}")
                check([row.text for row in rows] == [legacy, "Named", heading, "Duplicate", "Empty ID"],
                      f"{peer.name}: overwritten checklist entry")
                check(rows[2].findtext("./aside/p") == memo and
                      [n.text for n in rows[2].findall("./aside/ul/li")] == ["Nested", "Bullet"],
                      f"{peer.name}: lost the nested note")
                for index, priority in ((0, "4"), (2, "3")):
                    check(rows[index].get("data-reminder") == stamp and
                          json.loads(rows[index].get("data-reminder-repeat", "{}")) == rule,
                          f"{peer.name}: lost weekly schedule")
                    check(rows[index].get("data-priority") == (priority if peer is owner else None),
                          f"{peer.name}: copied or lost local priority")

        exchange(*peers)
        verify("Unnamed", "Original", "Memo")
        writer.replace_list("Unnamed", "Revised")
        writer.replace_list("Memo", "New note")
        owner.replace_list("Original", "New title")
        exchange(*peers)
        writer.stop()
        writer.start()
        exchange(*peers)
        verify("Revised", "New title", "New note")


def test_legacy_item_metadata(server):
    """An LI from a newer client may have only some of an older peer's state."""
    import html
    from xml.etree import ElementTree

    rule = dict(weekdays=[1, 3], startDate="2030-01-01", endDate="2030-12-31", time="09:00")
    marker = (
        '<span data-tasktrace-outstanding-state="true" hidden data-done="true" '
        'data-completed-at="2026-12-01T09:00:00Z" data-progress="60" '
        'data-reminder="2030-01-02T01:00:00Z" '
        f'data-reminder-repeat="{html.escape(json.dumps(rule))}"></span>'
    )

    def verify(peer, edited=False):
        body = peer.current_list()["comment"]
        rows = ElementTree.fromstring(f"<div>{body}</div>").findall("./ul/li")
        check([row.get("data-id") for row in rows] == ["entry", "open", "once"],
              f"{peer.name}: lost or duplicated a checklist row")
        for row in rows:
            key = row.get("data-id")
            done = key != "open"
            check((row.get("data-done") == "true") == done, f"{peer.name}: done {key}")
            expected_time = "2026-12-01T09:00:00Z" if done else None
            check(row.get("data-completed-at") == expected_time, f"{peer.name}: completed {key}")
            check(row.get("data-progress") == ("0" if key == "entry" else "60"),
                  f"{peer.name}: progress {key}")
            if key == "once":
                check(row.get("data-reminder") == "2030-01-03T01:00:00Z" and not row.get("data-reminder-repeat"),
                      f"{peer.name}: old repeat reappeared")
            else:
                check(row.get("data-reminder") == "2030-01-02T01:00:00Z" and
                      json.loads(row.get("data-reminder-repeat", "null")) == rule,
                      f"{peer.name}: lost recurrence {key}")
        if edited:
            check("New title" in body and "New memo" in body, f"{peer.name}: lost edit")

    with clients(server, "bob", "carol") as peers:
        owner, first, second = peers
        owner.post(checklist(
            f'<li data-id="entry" data-progress="0">{marker}Old title'
            '<aside data-tasktrace-outstanding-note="true" hidden><p>Old memo</p></aside></li>',
            f'<li data-id="open" data-done="false">{marker}Open</li>',
            f'<li data-id="once" data-reminder="2030-01-03T01:00:00Z">{marker}Once</li>',
        ))
        owner.sync()
        exchange(*peers)
        for peer in peers:
            verify(peer)
        first.replace_list("Old title", "New title")
        second.replace_list("Old memo", "New memo")
        exchange(*peers)
        for peer in peers:
            verify(peer, edited=True)


def test_quoted_daily_identity(server):
    """Pasting a daily entry in a memo must not overwrite its source or reuse its identity."""
    marker = re.compile(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->")

    def identity(body):
        encoded, = marker.findall(body)
        return json.loads(base64.urlsafe_b64decode(encoded + "==="))

    with clients(server, "bob") as peers:
        owner, writer = peers
        original = progress(owner.name, "Source report")
        source = identity(original)["id"]
        owner.post(original)
        exchange(*peers)
        source_rows = [peer.rows()[0]["id"] for peer in peers]

        listing = checklist(item("entry", "Title", original))
        created = writer.post(listing)
        check(writer.post(listing)["id"] == created["id"], "checklist retry created another record")
        check(not marker.search(created["comment"]), "saved a copied marker in the live checklist")
        exchange(*peers)

        before = writer.current_list()
        edited = before["comment"].replace("Source report", "Edited copy")
        for _ in range(2):
            writer.request("PUT", f'{writer.comments}/{before["id"]}', {"comment": edited},
                           previous=before["comment"], status=200)

        # An older writer persisted both the list and an unsent activity with
        # the source marker in the copied text and no ID of the activity's own.
        writer.stop()
        with closing(sqlite3.connect(writer.database)) as db:
            rows = db.execute("SELECT id,comment FROM task_comments WHERE task_id=? AND comment LIKE ?",
                              (writer.task_id, "%Edited copy%")).fetchall()
            check(len(rows) == 2, "a retried edit added history or lost the memo")
            for key, body in rows:
                copied = marker.sub("", body).replace("Edited copy", "Edited copy" + marker.search(original)[0])
                db.execute("UPDATE task_comments SET comment=? WHERE id=?", (copied, key))
            db.commit()
        writer.start()
        exchange(*peers)
        writer.replace_list("Edited copy", "Revised memo")
        exchange(*reversed(peers))
        latest = progress(owner.name, "New report").replace("<h3>", f'<h3 data-tasktrace-team-merged="{source}">')
        owner.request("POST", owner.comments, {"comment": latest}, previous=original, status=201)
        exchange(*peers)
        exchange(*reversed(peers))

        activity_ids = []
        for peer, row_id in zip(peers, source_rows):
            rows = peer.rows()
            saved, = [row["comment"] for row in rows if row["id"] == row_id]
            check(saved == original, f"{peer.name}: an activity replaced the original daily revision")
            check("Revised memo" in peer.current_list()["comment"], f"{peer.name}: missing memo edit")
            history = [identity(row["comment"]) for row in rows if 'data-item-id="entry"' in row["comment"]]
            check(len(history) == 3 and all(m["author"] == writer.name for m in history),
                  f"{peer.name}: missing, duplicated or misattributed activity")
            ids = {m["id"] for m in history}
            check(len(ids) == 3 and not ids.intersection({source, identity(latest)["id"]}),
                  f"{peer.name}: activity reused a daily ID")
            activity_ids.append(ids)
            export = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
            check(export.count("New report") == 1 and "Source report" not in export,
                  f"{peer.name}: wrong current daily entry")
        check(activity_ids[0] == activity_ids[1], "activity identities diverged")


def test_held_item_move_priorities(server):
    """A held edit keeps its personal priority even if a move is reversed before regrant."""
    for returned in (False, True):
        with clients(server, "bob") as peers:
            owner, writer = peers
            keep = item("keep", "Neighbor").replace('data-progress="0"', 'data-progress="20"')
            owner.post(checklist(item("entry", "Initial"), keep))
            exchange(*peers)
            writer.request("PUT", f"/tasktrace/tasks/{writer.task_id}/priority",
                           dict(outstanding_id="entry", priority=1))
            writer.replace_list('data-progress="0"', 'data-progress="55"')
            change_access(owner, writer, "root/outstanding/entry", False)
            writer.sync(pending=True)
            owner.replace_list('data-id="entry"', 'data-id="entry" data-done="true"')
            child = node_id(owner, "child")
            transfer(owner, owner.task_id, child)
            owner.sync()

            def verify(peer, location, priority, progress_value, completed):
                for node in ("root", "child"):
                    rows = task_entries(peer, node_id(peer, node))
                    check(len(rows) == int(location == node), f"{peer.name}: wrong item count in {node}")
                    if rows:
                        body, = rows
                        check(f'data-priority="{priority}"' in body, f"{peer.name}: lost personal priority")
                        check(f'data-progress="{progress_value}"' in body, f"{peer.name}: wrong progress")
                        check(('data-done="true"' in body) == completed, f"{peer.name}: wrong completion")

            for attempt in range(2):
                if attempt:
                    writer.stop()
                    writer.start()
                writer.sync(pending=True)
                verify(writer, "root", 1, 55, False)
                verify(owner, "child", 7, 0, True)
            destination = "child"
            if returned:
                transfer(owner, child, owner.task_id)
                owner.sync()
                writer.sync(pending=True)
                verify(writer, "root", 1, 55, False)
                destination = "root"
            change_access(owner, writer, destination + "/outstanding/entry", True)
            for _ in range(2):
                exchange(*peers)
                verify(writer, destination, 1, 55, True)
                verify(owner, destination, 7, 55, True)


def test_edits_during_removal(server):
    """Delete vs retain is one decision, even when several people edited different fields."""
    for first, competing, discard in ((0, False, False), (1, False, True), (1, True, False), (0, True, False)):
        with clients(server, "bob", "carol", "dave") as peers:
            owner, writer, editor, reviewer = peers
            owner.post(checklist(item("entry", "Original", "Before"), item("keep", "Neighbor")))
            exchange(*peers)
            remove_item(owner, "entry")
            writer.replace_list("Original", "Title A")
            picture = pixel((61, 101, 44))
            editor.replace_list("Before", "Revised memo" + editor.upload(picture))
            if competing:
                reviewer.replace_list("Original", "Title B")
            reviewer.replace_list('data-id="entry" data-progress="0"', 'data-id="entry" data-progress="80"')
            peers[first].sync()
            peers[1 - first].sync(conflicts=1)
            editor.sync(conflicts=1)
            reviewer.sync(conflicts=1)
            conflict, = owner.sync(conflicts=1)["conflicts"]
            values = [option["value"] for option in conflict["options"]]
            kept = [value for value in values if value]
            check(values.count("") == 1 and len(kept) == (2 if competing else 1),
                  f"wrong choices for deletion vs edits: {values}")
            for value in kept:
                check("Revised memo" in value and 'data-progress="80"' in value and "<img" in value,
                      f"choice lost a parallel update: {value}")
            title = "Title B" if competing else "Title A"
            chosen, = [value for value in kept if title in value]
            resolve_choice(owner, conflict, "" if discard else chosen)
            editor.stop()
            editor.start()
            exchange(*reversed(peers))
            exchange(*peers)
            for peer in peers:
                body = peer.current_list()["comment"]
                check(body.count("Neighbor") == 1, f"{peer.name}: unrelated item changed")
                if discard:
                    check('data-id="entry"' not in body, f"{peer.name}: discarded row revived")
                else:
                    row, = task_entries(peer, peer.task_id)
                    check(title in row and "Revised memo" in row and 'data-progress="80"' in row,
                          f"{peer.name}: missing parallel edit after decision")
                    peer.check_image(row, picture)


def test_undo_cleared_description_after_review(server):
    """A reviewed empty description is a real version, even when restored to the old text."""
    for later in (False, True):
        with clients(server, "bob") as peers:
            owner, member = peers
            original = "<p>Original</p>"
            change_task(owner, description=original)
            exchange(*peers)
            change_task(owner, description="<p>Alternative</p>")
            member.request("PATCH", f"/tasks/{member.task_id}", {"description": ""}, undo=True)
            step = member.request("GET", "/tasktrace/undo")["id"]
            owner.sync()
            member.sync(conflicts=1)
            conflict, = owner.sync(conflicts=1)["conflicts"]
            resolve_choice(owner, conflict, "")
            if later:
                # A subsequent edit to the same field must still compete.
                owner.sync()
                change_task(owner, description="<p>Replacement</p>")
                owner.sync()
            member.request("POST", "/tasktrace/undo", {"id": step})
            check_task(member, description=original)
            member.stop()
            member.start()
            if later:
                conflict, = member.sync(conflicts=1)["conflicts"]
                check({opt["value"] for opt in conflict["options"]} == {original, "<p>Replacement</p>"},
                      "description undo discarded or overwrote a later change")
                resolve_choice(member, conflict, original)
            exchange(*peers)
            for peer in peers:
                check_task(peer, description=original)


def test_restore_reviewed_removal(server):
    """Undo during review can arrive before or after a teammate's rename."""
    for first, keep, edit in ((False, False, ""), (True, False, ""), (False, True, "note"),
                              (True, True, ""), (True, True, "note"), (True, True, "title")):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            owner.post(checklist(item("entry", "Original", "Memo0"), item("keep", "Neighbor")))
            exchange(*peers)
            remove_item(owner, "entry", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            writer.replace_list("Original", "Renamed")
            left, right = (owner, writer) if first else (writer, owner)
            left.sync()
            right.sync(conflicts=1)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            revised, = [opt["value"] for opt in conflict["options"] if "Renamed" in opt["value"]]
            resolve_choice(reviewer, conflict, revised if keep else "")
            owner.request("POST", "/tasktrace/undo", {"id": step})
            if edit == "note":
                owner.replace_list("Memo0", "Updated")
            if edit == "title":
                owner.replace_list("Original", "Competing")
            owner.stop()
            owner.start()
            if edit == "title":
                conflict, = owner.sync(conflicts=1)["conflicts"]
                choices = [opt["value"] for opt in conflict["options"]]
                check(len(choices) == 2 and all(any(title in value for value in choices)
                                               for title in ("Competing", "Renamed")),
                      "conflicting changes to the restored title must stay visible")
                resolve_choice(owner, conflict, next(value for value in choices if "Renamed" in value))
            else:
                owner.sync()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    body = peer.current_list()["comment"]
                    title, note = ("Renamed" if keep else "Original"), ("Updated" if edit == "note" else "Memo0")
                    check(body.count('data-id="entry"') == 1 and title in body and note in body and "Neighbor" in body,
                          f"{peer.name}: restore failed (delete first={first}, keep={keep}, edit={edit})")


def test_restore_with_different_removal_base(server):
    """The member who renamed an old copy never saw the later memo that was removed."""
    with clients(server, "bob", "carol") as peers:
        owner, offline, reviewer = peers
        owner.post(checklist(item("entry", "Original", "Early memo"), item("keep", "Neighbor")))
        exchange(*peers)
        owner.replace_list("Early memo", "Later memo")
        exchange(owner, reviewer)
        remove_item(owner, "entry", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        owner.sync()
        offline.replace_list("Original", "Renamed")
        offline.sync(conflicts=1)
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        selected, = [opt["value"] for opt in conflict["options"] if "Renamed" in opt["value"]]
        resolve_choice(reviewer, conflict, selected)
        owner.request("POST", "/tasktrace/undo", {"id": step})
        conflict, = owner.sync(conflicts=1)["conflicts"]
        choices = [opt["value"] for opt in conflict["options"]]
        check(any("Early memo" in value for value in choices) and any("Later memo" in value for value in choices),
              "an undo from a different baseline silently replaced the reviewed memo")
        resolve_choice(owner, conflict, next(value for value in choices if "Renamed" in value))
        exchange(*peers)
        for peer in peers:
            body = peer.current_list()["comment"]
            check("Renamed" in body and "Early memo" in body and "Later memo" not in body,
                  f"{peer.name}: replayed a deletion from another baseline")


def test_notice_withdrawn_discussion(server):
    """A deletion wins over two offline edits, a delayed delivery and an edit saved during review."""
    with clients(server, "bob", "carol") as (owner, first, reader):
        second = Peer(server, first.root / "second-device", first.name)
        try:
            second.start()
            second.project = second.request("POST", "/projects", {"title": "Second"})["id"]
            second.import_from(owner)
            second.sync()
            peers = owner, first, second, reader

            def change(peer, text, replacement=None):
                row, = [r for r in peer.rows() if text in r["comment"]]
                body = {"comment": f"<p>{replacement}</p>"} if replacement else None
                peer.request("PUT" if body else "DELETE", f'{peer.comments}/{row["id"]}', body,
                             previous=row["comment"])

            def check_target(text):
                for peer in (owner, reader):
                    notices = peer.sync()["notifications"]
                    check(len(notices) == 1, f"{peer.name}: unexpected notices for {text}: {len(notices)}")
                    notice, = notices
                    row, = [r for r in peer.rows() if text in r["comment"]]
                    check(notice["actor"] == first.name and notice.get("comment_id") == row["id"],
                          f"{peer.name}: notice did not target {text}")
                    peer.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})

            first.post("<p>Withdraw before sync</p>")
            first.post("<p>Withdraw during review</p>")
            first.post("<p>Original</p>")
            exchange(*peers)
            for peer in (owner, reader):
                peer.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})

            change(first, "Withdraw before sync", "Offline one")
            change(second, "Withdraw before sync", "Offline two")
            change(first, "Original", "Still live")
            change(owner, "Withdraw before sync")
            owner.sync()
            first.sync()
            second.sync()
            exchange(*peers)
            check_target("Still live")

            blocked = owner.folder / "notifications" / reader.name
            blocked.rmdir()
            blocked.write_text("temporarily unavailable", encoding="utf-8")
            first.post("<p>Withdraw before retry</p>")
            first.post("<p>Deliver after retry</p>")
            first.sync()
            check(len(owner.sync()["notifications"]) == 2, "first delivery failed")
            change(owner, "Withdraw before retry")
            owner.sync()
            blocked.unlink()
            first.sync()
            # Already-delivered notices remain in the owner's history.
            owner.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})
            exchange(*peers)
            retry, = reader.sync()["notifications"]
            row, = [r for r in reader.rows() if "Deliver after retry" in r["comment"]]
            check(retry.get("comment_id") == row["id"], "retried a withdrawn comment")
            reader.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})

            conflict = competing_titles(owner, first)
            change(first, "Withdraw during review", "Review edit")
            change(first, "Still live", "Reviewed discussion")
            change(owner, "Withdraw during review")
            owner.sync(conflicts=1)
            resolve_choice(first, conflict, "Second title")
            exchange(*peers)
            check_target("Reviewed discussion")
            for peer in peers:
                check(len(peer.rows()) == 2, f"{peer.name}: a withdrawn discussion returned")
        finally:
            second.stop()


def test_grouped_daily_review(server):
    """Two reviewers see both drafts, or two writers share just one draft."""
    for review_both in (True, False):
        with clients(server, "bob", "carol", "dave") as peers:
            left, right, reviewer, extra = peers
            cases = {
                21: ("A2 B1", "A1 B2", "A2 B2 C1 D1 E0", "A2 B1 C1 D1 E1"),
                22: ("A0 B1", "A1 B0", "A0 B0 C1 D1 E0", "A0 B1 C1 D1 E1"),
                23: ("B1", "A1 B2", "B2 C1 D1 E0", "B1 C1 D1 E1"),
            }
            for day in cases:
                save_reviewed_revision(right, right, day, "base", "A0 B0 C0 D0 E0")
            exchange(*peers)
            for day in cases:
                save_reviewed_revision(left, right, day, "left", "A1 B0 C0 D0 E0", ("base",))
                save_reviewed_revision(right, right, day, "right", "A0 B1 C0 D0 E0", ("base",))
            left.sync()
            if not review_both:
                extra.sync()
            # Hide all publications that already carry the left edit.
            hidden = []
            try:
                for peer in ([left] if review_both else [left, extra]):
                    path = left.folder / "actors" / peer.name / (peer.state["device_id"] + ".json")
                    if path.exists():
                        path.rename(path.with_suffix(".offline"))
                        hidden.append(path)
                right.sync()
            finally:
                for path in hidden:
                    path.with_suffix(".offline").rename(path)
            reviewer.sync()
            if review_both:
                extra.sync()
            sizes = (2, 2, 3, 3 if review_both else 2)
            check([len(p.rows()) for p in peers] == [n * len(cases) for n in sizes], "wrong initial histories")
            both = ("left", "right", "base")
            expected = {}
            for day, (first, second, reviewed, separate) in cases.items():
                save_reviewed_revision(reviewer, right, day, "review", first + " C0 D0 E0", both)
                save_reviewed_revision(left, right, day, "side-l", "A1 B0 C1 D0 E0", ("left", "base"))
                save_reviewed_revision(right, right, day, "side-r", "A0 B1 C0 D1 E0", ("right", "base"))
                if review_both:
                    save_reviewed_revision(extra, right, day, "second", second + " C0 D0 E0", both)
                else:
                    save_reviewed_revision(extra, right, day, "second", "A1 B0 C0 D0 E1", ("left", "base"))
                expected[day] = reviewed if review_both else separate
            exchange(*peers)
            check_daily_projection(peers, right, expected, 7 * len(cases))
            extra.stop()
            extra.start()
            exchange(*reversed(peers))
            check_daily_projection(peers, right, expected, 7 * len(cases))


def test_interrupted_resolution(server):
    """A decision survives a partial publish without treating the restart as a second computer."""
    for stage in ("snapshot", "state", "revert", "child"):
        with clients(server, "bob") as peers:
            owner, member = peers
            reviewer, writer = peers if stage == "child" else (member, owner)
            row = competing_titles(writer, reviewer)
            decision = dict(share_id=owner.share, resolutions=[dict(conflict_id=row["id"], value="First title")])
            actor, = (owner.folder / "actors" / reviewer.name).glob("*.json")
            target = actor if stage == "snapshot" else reviewer.data / "team-sync.json"
            if stage == "child":
                child = reviewer.task("New child", reviewer.task_id)
            # Windows allows reads but blocks replacement of the open file.
            with target.open("rb"):
                reviewer.request("POST", RESOLVE, decision, status=422)
            check_task(reviewer, title="Second title")
            reviewer.stop()
            writer.sync()
            check_task(writer, title="First title")
            if stage == "child":
                nodes = writer.state["bindings"][0]["node_tasks"]
                node, = set(nodes) - {"root", "child"}
                writer.request("PATCH", f"/tasks/{nodes[node]}", dict(title="Revised child"))
            change_task(writer, title="Later edit")
            writer.sync()
            reviewer.start()
            if stage == "state":
                reviewer.sync()
            else:
                change_task(reviewer, title="Shared")
                conflict = expect_title_conflict(reviewer, "Shared", "Later edit")
                resolve_choice(reviewer, conflict, "Shared")
            exchange(*peers)
            check(list(actor.parent.glob("*.json")) == [actor], "interrupted review split the writer identity")
            for peer in peers:
                check_task(peer, title="Later edit" if stage == "state" else "Shared")
                if stage == "child":
                    ids = peer.state["bindings"][0]["node_tasks"]
                    check(set(ids) == set(nodes), "duplicate child after review")
                    task = peer.request("GET", f"/tasks/{ids[node]}")
                    check(task["title"] == "Revised child", "child revision lost after review")
            if stage == "child":
                check(reviewer.state["bindings"][0]["node_tasks"][node] == child, "detached child after review")

    # An old dialog must not replace the unfinished journal by resolving
    # a different row. Both edits must survive until the next full sync.
    with clients(server, "bob") as peers:
        owner, reviewer = peers
        change_task(owner, title="First title", description="First note")
        change_task(reviewer, title="Second title", description="Second note")
        owner.sync()
        rows = reviewer.sync(conflicts=2)["conflicts"]

        def first_choice(row):
            value = next(o["value"] for o in row["options"] if o["value"].startswith("First"))
            return dict(share_id=owner.share, resolutions=[dict(conflict_id=row["id"], value=value)])

        choices = {row["field"]: first_choice(row) for row in rows}
        with (reviewer.data / "team-sync.json").open("rb"):
            reviewer.request("POST", RESOLVE, choices["title"], status=422)
        reviewer.stop()
        reviewer.start()
        change_task(reviewer, title="Shared")
        rejected = reviewer.request("POST", RESOLVE, choices["description"], status=409)
        check(rejected["code"] == 4099, "missing stale review rejection")
        owner.sync(conflicts=1)
        change_task(owner, title="Later title")
        owner.sync(conflicts=1)
        current = reviewer.sync(conflicts=2)["conflicts"]
        expected = {"title": {"Later title", "Shared"}, "description": {"First note", "Second note"}}
        actual = {row["field"]: {o["value"] for o in row["options"]} for row in current}
        check(actual == expected, f"missing choices after recovery: {actual}")
        selected = {"title": "Shared", "description": "First note"}
        answers = [dict(conflict_id=row["id"], value=selected[row["field"]]) for row in current]
        reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=answers), status=201)
        exchange(*peers)
        for peer in peers:
            check_task(peer, **selected)


def test_note_ownership(server):
    """Concurrent title and memo edits must not promote copied child notes to the parent."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(
            '<li data-id="entry">Old title<aside data-tasktrace-outstanding-note="true" hidden>'
            '<p>Old memo</p><ul><li>Bullet<aside data-tasktrace-outstanding-note="true" hidden>'
            'Inside child</aside></li></ul><p>End</p></aside></li>',
            '<li data-id="other">Old subject<aside data-tasktrace-outstanding-note hidden>Original</aside></li>',
        ))
        exchange(*peers)
        for peer in peers:
            check("Old title" in peer.current_list()["comment"], f"{peer.name}: activity replaced list")
        writer.replace_list("Old title", "New title")
        writer.replace_list("Old subject", "New subject")
        reviewer.replace_list("Old memo", "New memo")
        reviewer.replace_list("Original", "Revised")
        exchange(*peers)
        exchange(*reversed(peers))
        for peer in peers:
            body = peer.current_list()["comment"]
            check(body.count('<li data-id=') == 2, f"{peer.name}: nested bullet promoted to an item")
            activity = [row for row in peer.history() if 'data-tasktrace-comment-type="item-activity"' in row]
            check(len(activity) == 6, f"{peer.name}: expected six distinct item history entries, got {len(activity)}")
            for part in ("New title", "New subject", "New memo", "Inside child", "End", "Revised"):
                check(body.count(part) == 1, f"{peer.name}: lost or duplicated {part}")


def test_nested_checklist_undo(server):
    """Nested note bullets may reuse row IDs. Only undo changes to actual checklist rows."""
    from xml.etree import ElementTree

    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        nested = ('<aside data-tasktrace-outstanding-note="true" hidden><p>Memo</p><ul>'
                  '<li data-id="entry">Bullet</li><li data-id="item-0">Point</li>'
                  '<li>Plain</li></ul></aside>')
        owner.post(checklist(
            '<li>First</li>',
            item("item-0", "Second"),
            f'<li data-id="entry" data-priority="3">Original{nested}</li>',
            item("entry", "Duplicate"),
        ))
        exchange(*peers)

        def verify(title, bullet):
            for peer in peers:
                body = peer.current_list()["comment"]
                rows = ElementTree.fromstring(f"<div>{body}</div>").findall("./ul/li")
                check([row.get("data-id") for row in rows] == ["item-0-1", "item-0", "entry", "item-3"],
                      f"{peer.name}: ambiguous row ID after undo")
                check([row.text for row in rows] == ["First", "Second", title, "Revised"],
                      f"{peer.name}: undo lost a shared edit")
                check([row.text for row in rows[2].findall("./aside/ul/li")] == [bullet, "Point", "Plain"],
                      f"{peer.name}: undo affected a nested bullet")
                check(rows[2].get("data-priority") == ("3" if peer is owner else None),
                      f"{peer.name}: copied or lost local priority")

        owner.replace_list("Original", "Draft", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        writer.replace_list("Bullet", "Edited")
        reviewer.replace_list("Duplicate", "Revised")
        exchange(*peers)
        verify("Draft", "Edited")
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        verify("Original", "Edited")

        owner.replace_list("Edited", "Mine", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        writer.replace_list("Mine", "Newer")
        exchange(*peers)
        owner.request("POST", "/tasktrace/undo", {"id": step}, status=409)
        exchange(*peers)
        verify("Original", "Newer")


def test_review_title_photo(server):
    """A title decision survives an independent photo edit, and vice versa."""
    for mode in ("drop", "rename", "keep"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            original = pixel((66, 80, 31))
            owner.post(checklist(item("entry", "Title0" + owner.upload(original), "Note0"), item("keep", "Neighbor")))
            exchange(*peers)
            pictures = [pixel((12, 71, 222)), pixel((20, 121, 39))]
            for i, peer in enumerate((owner, writer)):
                if mode == "rename":
                    image, = re.findall(r'<img [^>]+>', peer.current_list()["comment"])
                    peer.replace_list(image, peer.upload(pictures[i]))
                else:
                    peer.replace_list("Title0", "Title" + peer.name)
                peer.sync(conflicts=i)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            choice = next(opt["value"] for opt in conflict["options"] if opt["author"] == "bob")
            if mode == "rename":
                owner.replace_list("Title0", "Updated")
            elif mode == "drop":
                image, = re.findall(r'<img [^>]+>', owner.current_list()["comment"])
                owner.replace_list(image, "")
            else:
                owner.replace_list("Note0", "Note final")
            owner.sync(conflicts=1)
            resolve_choice(reviewer, conflict, choice)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row = peer.current_list()["comment"]
                    title = "Updated" if mode == "rename" else "Titlebob"
                    note = "Note final" if mode == "keep" else "Note0"
                    check(row.count(title) == row.count(note) == row.count("Neighbor") == 1,
                          f"{mode} {peer.name}: lost independent text or duplicated a row")
                    if mode == "drop":
                        check("<img" not in row, f"{peer.name}: restored a deleted photo")
                    else:
                        check(row.count("<img") == 1, f"{peer.name}: duplicate or lost photo")
                        peer.check_image(row, pictures[1] if mode == "rename" else original)


def test_recompleted_item(server):
    """An offline uncheck and a fresh completion need a choice. Notes merge either way."""
    start = "2026-12-18T07:00:00.000Z"
    newer = "2026-12-18T08:00:00.000Z"
    latest = "2026-12-18T09:00:00.000Z"

    def update(peer, stamp=None):
        row = peer.current_list()["comment"]
        updated = re.sub(' data-done="[^"]*"| data-completed-at="[^"]*"', "", row)
        if stamp:
            updated = updated.replace('data-id="entry"', f'data-id="entry" data-done="true" data-completed-at="{stamp}"')
        peer.replace_list(row, updated)

    for mode in ("done_then_open", "open_then_done", "two_done", "done_plus_note", "note_then_done"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            entry = item("entry", "Heading", "Initial memo").replace('data-progress="0"', 'data-progress="40"')
            owner.post(checklist(entry.replace('data-done="false"', f'data-done="true" data-completed-at="{start}"')))
            exchange(*peers)
            update(owner)
            update(owner, newer)
            if mode not in ("done_plus_note", "note_then_done"):
                update(writer)
                if mode == "two_done":
                    update(writer, latest)
            writer.replace_list("Initial memo", "Writer update")
            first, second = (writer, owner) if mode in ("open_then_done", "note_then_done") else (owner, writer)
            first.sync()
            if mode in ("done_then_open", "open_then_done"):
                second.sync(conflicts=1)
                conflict, = reviewer.sync(conflicts=1)["conflicts"]
                options = [option["value"] for option in conflict["options"]]
                checked, = [v for v in options if newer in v]
                reopened, = [v for v in options if 'data-done="true"' not in v]
                resolve_choice(reviewer, conflict, checked if mode == "done_then_open" else reopened)
            else:
                second.sync()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row = peer.current_list()["comment"]
                    check('data-progress="40"' in row and "Writer update" in row,
                          f"{mode} {peer.name}: lost independent progress or note")
                    if mode == "open_then_done":
                        check('data-done="true"' not in row and "data-completed-at" not in row,
                              f"{peer.name}: stale completion restored")
                    else:
                        check(newer in row and 'data-done="true"' in row,
                              f"{mode} {peer.name}: lost fresh completion")


def test_direct_move_after_intermediate_decision(server):
    """The direct mover never edited against the choice at the intervening task."""
    for edit_first, prior_review in ((False, False), (True, False), (False, True)):
        for fresh in (False, True):
            with clients(server, "bob", "carol") as peers:
                mover, writer, offline = peers
                mover.task("Destination", mover.task_id)
                mover.post(checklist(item("entry", "Title", "Initial"), item("keep", "Neighbor")))
                exchange(*peers)
                end, = set(mover.state["bindings"][0]["node_tasks"]) - {"root", "child"}
                first_note = offline_note = "Initial"
                if prior_review:
                    # A pending decision on the original task rebases the move,
                    # invalidating the old removal receipt on the offline client.
                    first_note, offline_note = "Retained", "Discarded"
                    mover.replace_list("Initial", first_note)
                    offline.replace_list("Initial", offline_note)
                    mover.sync()
                    offline.sync(conflicts=1)
                    previous, = writer.sync(conflicts=1)["conflicts"]
                    resolve_choice(writer, previous, next(o["value"] for o in previous["options"]
                                                          if first_note in o["value"]))
                    exchange(mover, writer)
                transfer(offline, offline.task_id, node_id(offline, end))
                offline.task_id = node_id(offline, end)
                stamp = "2026-12-12T11:00:00Z"
                offline.replace_list('data-id="entry"', f'data-id="entry" data-done="true" data-completed-at="{stamp}"')
                offline.replace_list('data-progress="0"', 'data-progress="60"')
                if fresh:
                    offline.replace_list(offline_note, "Fresh note")
                offline.stop()

                transfer(mover, mover.task_id, node_id(mover, "child"))
                mover.task_id = node_id(mover, "child")
                mover.replace_list(first_note, "Chosen note")
                writer.replace_list(first_note, "Rejected note")
                first, second = (writer, mover) if edit_first else (mover, writer)
                first.sync()
                second.sync(conflicts=1)
                conflict, = mover.sync(conflicts=1)["conflicts"]
                chosen, = [o["value"] for o in conflict["options"] if "Chosen note" in o["value"]]
                resolve_choice(mover, conflict, chosen)
                mover.sync()
                transfer(mover, mover.task_id, node_id(mover, end))
                mover.sync()

                offline.start()
                result = offline.sync(conflicts=int(fresh))
                if fresh:
                    conflict, = result["conflicts"]
                    values = [o["value"] for o in conflict["options"]]
                    check(conflict["node_id"] == end and len(values) == 2 and
                          any("Chosen note" in v for v in values) and any("Fresh note" in v for v in values),
                          "the new note must compete with the accepted note at the final task")
                    resolve_choice(offline, conflict, next(v for v in values if "Fresh note" in v))
                for _ in range(2):
                    exchange(*peers)
                    for peer in peers:
                        for old in ("root", "child"):
                            check(not task_entries(peer, node_id(peer, old)), "a retired copy returned")
                        row, = task_entries(peer, node_id(peer, end))
                        expected = "Fresh note" if fresh else "Chosen note"
                        check(all(v in row for v in (expected, 'data-done="true"', stamp, 'data-progress="60"')),
                              f"{peer.name}: lost the selected note or independent status")
                        check(offline_note not in row and "Rejected note" not in row, "stale note returned")
                        peer.task_id = node_id(peer, "root")
                        check("Neighbor" in peer.current_list()["comment"], "lost neighboring entry")


def test_same_destination_priorities(server):
    """A member cannot see the destination during a shared move and possible return."""
    for returned in (True, False):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reader = peers
            owner.post(checklist(item("entry", "Title", "Memo"), item("keep", "Neighbor")))
            exchange(*peers)
            for i, peer in enumerate(peers):
                peer.request("PUT", f"/tasktrace/tasks/{peer.task_id}/priority",
                             dict(outstanding_id="entry", priority=i))
                peer.sync()
            for peer in (owner, writer):
                transfer(peer, peer.task_id, node_id(peer, "child"))
                peer.task_id = node_id(peer, "child")
            owner.replace_list("Memo", "New note")
            writer.replace_list("Title", "New title")
            owner.sync()
            writer.sync()
            change_access(owner, reader, "child", False, readable=False)
            reader.sync()
            check(not task_entries(reader, reader.task_id), "retired item returned")
            reader.stop()
            reader.start()
            reader.sync()
            if returned:
                transfer(owner, owner.task_id, node_id(owner, "root"))
                owner.sync()
                change_access(owner, reader, "root/outstanding/entry", True)
            change_access(owner, reader, "child", True)
            for _ in range(2):
                exchange(*peers)
                for i, peer in enumerate(peers):
                    expected, old = ("root", "child") if returned else ("child", "root")
                    row, = task_entries(peer, node_id(peer, expected))
                    check(not task_entries(peer, node_id(peer, old)), "duplicate after parallel moves")
                    check("New title" in row and "New note" in row, "lost a concurrent edit")
                    check(f'data-priority="{i}"' in row, f"{peer.name}: priority lost on {expected}")
                    check(not peer.state["bindings"][0].get("deferred_priorities"), "priority still deferred")
            manifest = read_json(owner.folder / "manifest.json")
            check("deferred_priorities" not in manifest and "outstanding_priorities" not in manifest,
                  "personal priority tracking reached the shared manifest")


def test_unequal_shared_insertions(server):
    """One author extended a new paragraph while another revised its neighbor."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, offline = peers
        cases = {
            11: ("A0 B0 C0 D0", "A0 B1 C0", "A1 B0", "A1 B1 C0 D0"),
            12: ("A0 B0 C0", "A0 B1 C0 D0", "A1 B0", "A1 B1 C0 D0"),
            13: ("D0 C0 A0 B0", "C0 A1 B0", "A0 B1", "D0 C0 A1 B1"),
            14: ("C0 A0 B0", "D0 C0 A1 B0", "A0 B1", "D0 C0 A1 B1"),
        }
        for day in cases:
            save_reviewed_revision(writer, writer, day, "base", "A0 B0")
        exchange(*peers)
        for i, peer in enumerate(peers):
            for day, values in cases.items():
                save_reviewed_revision(peer, writer, day, peer.name, values[i], ("base",))
        exchange(owner, writer)
        offline.stop()
        offline.start()
        expected = {day: values[-1] for day, values in cases.items()}
        for group in (peers, reversed(peers)):
            exchange(*group)
            check_daily_projection(peers, writer, expected, 4 * len(cases))

    # The owner and one author on two devices can also edit one discussion directly.
    with clients(server, "bob") as (owner, writer), ExitStack() as stack:
        late = Peer(server, owner.root / "late-author", writer.name)
        stack.callback(late.stop)
        late.start()
        late.project = late.request("POST", "/projects", {"title": "Second computer"})["id"]
        late.import_from(owner)
        peers = (owner, writer, late)
        writer.post("<p>A0</p><p>B0</p>")
        exchange(*peers)
        for peer, words in zip(peers, cases[11][:3]):
            row, = peer.rows()
            body = "".join(f"<p>{word}</p>" for word in words.split())
            peer.request("PUT", f'{peer.comments}/{row["id"]}', {"comment": body}, previous=row["comment"])
        exchange(owner, writer)
        late.stop()
        late.start()
        for group in (peers, reversed(peers)):
            exchange(*group)
            for peer in peers:
                row, = peer.history()
                actual = row.split("<!--tasktrace-team:", 1)[0]
                check(actual == "<p>A1</p><p>B1</p><p>C0</p><p>D0</p>", f"{peer.name}: duplicated discussion {actual}")


def test_offline_revert_across_decisions(server):
    """A member can miss two decisions, including one which accepted their own edit."""
    for revert in (True, False):
        with clients(server, "bob", "carol", "dan") as peers:
            owner, writer, first, second = peers
            competing_titles(owner, writer)
            row = expect_title_conflict(first, "First title", "Second title")
            resolve_choice(first, row, "Second title")
            owner.sync()
            second.sync()
            if revert:
                change_task(writer, title="Shared")
            writer.stop()
            change_task(owner, title="Third title")
            change_task(second, title="Fourth title")
            owner.sync()
            row = expect_title_conflict(second, "Third title", "Fourth title")
            resolve_choice(second, row, "Fourth title")
            owner.sync()
            first.sync()
            writer.start()
            if revert:
                row = expect_title_conflict(writer, "Shared", "Fourth title")
                check_task(writer, title="Shared")
                resolve_choice(writer, row, "Shared")
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check_task(peer, title="Shared" if revert else "Fourth title")


def test_concurrent_agreement_after_neighbors_change(server):
    """Agreement and independent edits survive an offline replay after all original lines changed."""
    cases = (
        ("Final|Tail|Added", "Final|Tail", "Old|End", "Final|End|Added"),
        ("Final|Added|Tail", "Final|Tail", "Old|End", "Final|Added|End"),
        ("Added|Final|Tail", "Final|Tail", "Old|End", "Added|Final|End"),
        ("Final|Tail|New", "Final|Tail|Added", "Old|End", "Final|End|New|Added"),
        ("Final|Tail", "Final|Tail", "Old|End", "Final|End"),
        ("Added|Final|Tail", "Final|Tail", "Old|Tail|After", "Added|Final|Tail|After"),
        ("Added|More|Final|Tail", "Final|Tail", "Old|Tail", "Added|More|Final|Tail"),
        ("Added|Final|Tail", "Final|Tail|More", "Old|Tail", "Added|Final|Tail|More"),
    )
    for index, (first, second, third, expected) in enumerate(cases):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, offline, other, reviewer = peers
            boundary = "<br/>" if index % 2 else "</p><p>"

            def value(text):
                return "<p>" + text.replace("|", boundary) + "</p>"

            def submit(peer, before, after):
                change_task(peer, description=value(after))
                peer.replace_list(value(before), value(after))

            base = "Old|Tail"
            change_task(owner, description=value(base))
            owner.post(checklist(item("entry", "Review", base.replace("|", boundary))))
            exchange(*peers)
            submit(owner, base, "Interim|Tail")
            owner.sync()
            submit(offline, base, second)
            offline.sync(conflicts=2)
            offline.stop()
            if third != base:
                submit(other, base, third)
                other.sync(conflicts=2)
            submit(owner, "Interim|Tail", first)
            owner.sync()
            reviewer.sync()
            check_task(reviewer, description=value(expected))
            check(value(expected) in reviewer.current_list()["comment"], "note lost an independent change")

            # None of the writers should reopen the completed merge or undo
            # the next revision, even if their old draft lost every anchor.
            next_text = expected.replace("Final", "Reviewed")
            submit(reviewer, expected, next_text)
            reviewer.sync()
            offline.start()
            for group in (reversed(peers), peers):
                exchange(*group)
                for peer in peers:
                    check_task(peer, description=value(next_text))
                    note, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                    check(note == value(next_text), f"{peer.name}: stale note or duplicate {note}")


def test_late_contributors(server):
    """Only decide the disputed line when two members save after review opens."""
    for boundary in ("<br/>", "</p><p>"):
        with clients(server, "bob", "carol", "eve", "dan") as peers:
            owner, first, second, third, reviewer = peers

            def body(title="Original", a="Left", b="Right"):
                return "<p>" + boundary.join([title, a, "Marker", b]) + "</p>"

            base = body()
            change_task(owner, description=base)
            owner.post(checklist(item("entry", "Title", base[3:-4])))
            exchange(*peers)
            for peer, text in ((owner, body("Alpha")), (first, body("Beta")),
                               (second, body(a="Left-new")), (third, body(b="Right-new"))):
                change_task(peer, description=text)
                peer.replace_list(base, text)
            owner.sync()
            first.sync(conflicts=2)
            rows = reviewer.sync(conflicts=2)["conflicts"]
            choices = []
            for row in rows:
                pick = "Alpha" if row["field"] == "description" else "Beta"
                selected, = [v["value"] for v in row["options"] if pick in v["value"]]
                choices.append(dict(conflict_id=row["id"], value=selected))

            third.stop()
            second.sync(conflicts=2)
            third.start()
            third.sync(conflicts=2)
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            check(not result["conflicts"], "new edit reopened resolved conflict")
            for group in (peers, reversed(peers)):
                exchange(*group)
                for peer in peers:
                    check_task(peer, description=body("Alpha", "Left-new", "Right-new"))
                    check(body("Beta", "Left-new", "Right-new") in peer.current_list()["comment"],
                          f"{peer.name}: lost edits during review")


def test_swapped_authors_during_review(server):
    """The same set of values is not the same review after two authors exchange edits."""
    with clients(server, "bob", "carol", "eve") as peers:
        owner, bob, carol, reviewer = peers
        owner.post(checklist(item("entry", "Title0", "Note0")))
        exchange(*peers)

        def replace(peer, before, after):
            for label in ("Title", "Note"):
                peer.replace_list(label + before, label + after)
            peer.request("POST", SYNC)

        replace(owner, "0", "A")
        replace(bob, "0", "B")
        replace(carol, "0", "C")
        row, = reviewer.sync(conflicts=1)["conflicts"]
        variants = [row["base"], *[r["value"] for r in row["options"]]]
        picks = {k: next(i for i, v in enumerate(variants) if text in v)
                 for k, text in (("content", "TitleB"), ("note", "NoteC"))}
        replace(bob, "B", "C")
        replace(carol, "C", "B")
        latest, = owner.sync(conflicts=1)["conflicts"]
        check(row["id"] != latest["id"] and
              sorted(variants) == sorted([latest["base"], *[r["value"] for r in latest["options"]]]),
              "expected only the attribution to change")
        for choice in (dict(value="", item_choices=picks), dict(value=variants[picks["content"]])):
            selection = dict(conflict_id=row["id"], **choice)
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[selection]), status=409)
            check(result.get("code") == 4099, "incorrect stale conflict error")
        fresh, = reviewer.sync(conflicts=1)["conflicts"]
        check(fresh["id"] == latest["id"], "stale decision replaced the current dispute")
        resolve_choice(reviewer, fresh, variants[picks["content"]])
        exchange(*peers)
        for peer in peers:
            entry, = task_entries(peer, peer.task_id)
            check("TitleB" in entry and "NoteB" in entry, "freshly reviewed choice lost")


def test_soft_break_review_edges(server):
    """An independent line before or after a disputed paragraph does not change its choices."""
    for prepend in (True, False):
        with clients(server, "bob", "carol") as peers:
            owner, writer, late = peers

            def body(start="Begin", end="End", extra=False):
                rows = [start, "Middle", end]
                if extra:
                    rows.insert(0 if prepend else len(rows), "New")
                return "<p>" + "<br/>".join(rows) + "</p>"

            change_task(owner, description=body())
            owner.post(checklist(item("entry", "Caption", body()[3:-4])))
            exchange(*peers)
            for peer, text in ((owner, body("First", "End-A")), (writer, body("Second", "End-B"))):
                change_task(peer, description=text)
                peer.replace_list(body(), text)
            owner.sync()
            rows = writer.sync(conflicts=2)["conflicts"]
            change_task(late, description=body(extra=True))
            late.replace_list(body(), body(extra=True))
            late.sync(conflicts=2)
            choices = []
            for row in rows:
                prefix = "description:" if row["field"] == "description" else "note:"
                variants = [row["base"], *[r["value"] for r in row["options"]]]
                check(row.get("line_fields") == [1, 3], "wrong original lines")
                picks = {prefix + k: next(i for i, v in enumerate(variants) if text in v)
                         for k, text in (("1", "First"), ("3", "End-B"))}
                choices.append(dict(conflict_id=row["id"], value="", item_choices=picks))
            result = writer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            check(not result["conflicts"], "rejected an independent soft break")
            exchange(*peers)
            for peer in peers:
                expected = body("First", "End-B", True)
                check_task(peer, description=expected)
                check(expected in peer.current_list()["comment"], "independent note line lost")


def test_revalidated_partial_review(server):
    """A second reviewer must retire a decision that included a late progress update."""
    with clients(server, "bob", "carol", "dave") as peers:
        owner, writer, first, second = peers
        owner.post(checklist(item("entry", "Initial", "Memo")))
        exchange(*peers)
        for peer in (owner, writer):
            change_task(peer, title="Task " + peer.name)
            peer.replace_list("Initial", "Entry " + peer.name)
        owner.sync()
        writer.sync(conflicts=2)
        left = first.sync(conflicts=2)["conflicts"]
        right = second.sync(conflicts=2)["conflicts"]

        def choose(peer, rows, field, text, status=201):
            row, = [r for r in rows if r["field"] == field]
            value, = [o["value"] for o in row["options"] if text in o["value"]]
            choice = dict(conflict_id=row["id"], value=value)
            return peer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]), status=status)

        owner.replace_list('data-progress="0"', 'data-progress="30"')
        owner.sync(conflicts=2)
        result = choose(first, left, "outstanding:entry", "Entry bob")
        check([row["field"] for row in result["conflicts"]] == ["title"], "wrong first decision")
        result = choose(second, right, "title", "Task alice")
        stale = choose(second, right, "outstanding:entry", "Entry alice", status=409)
        check(stale["code"] == 4099, "stale decision was not rejected")
        saved = second.state["bindings"][0]
        second.stop()
        second.start()
        exchange(*peers)
        for peer in peers:
            check_task(peer, title="Task alice")
            entry, = task_entries(peer, peer.task_id)
            check("Entry bob" in entry and 'data-progress="30"' in entry, "late progress or choice lost")
        for source in (result, result["bindings"][0], saved):
            fields = [r["field"] for r in source.get("conflicts", [])]
            check(not fields, f"already decided fields remained after revalidation: {fields}")


def test_independent_line_decisions(server):
    with clients(server, "bob", "carol", "dave", "eve") as peers:
        owner, first, second, third, reviewer = peers

        def body(a="Original", b="Before"):
            return f"<p>{a}</p><p>Anchor</p><p>{b}</p>"

        base = body()
        change_task(owner, description=base)
        owner.post(checklist(item("entry", "Title", base[3:-4])))
        exchange(*peers)
        for peer, text in ((owner, body("Alpha")), (first, body("Beta")),
                           (second, body(b="Delta")), (third, body(b="Gamma"))):
            change_task(peer, description=text)
            peer.replace_list(base, text)
        for peer in (owner, first, second, third):
            peer.request("POST", SYNC)
        status = reviewer.sync(conflicts=2)
        for field, prefix, last in (("description", "description:", "Gamma"), ("outstanding:entry", "note:", "Delta")):
            row = next(c for c in status["conflicts"] if c["field"] == field)
            check(row.get("line_fields") == [1, 3], f"{field}: incorrect disputed lines")
            choices = {prefix + number: next(i for i, option in enumerate(row["options"], 1) if text in option["value"])
                       for number, text in (("1", "Beta"), ("3", last))}
            selection = dict(conflict_id=row["id"], value="", item_choices=choices)
            target = "root" if field == "description" else "root/outstanding/entry"
            # The dialog was already open when write permission was withdrawn.
            change_access(owner, reviewer, target, False)
            reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[selection]), status=403)
            change_access(owner, reviewer, target, True)
            status = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[selection]), status=201)
            check(len(status["conflicts"]) == (1 if field == "description" else 0), "wrong remaining disputes")
        reviewer.stop()
        reviewer.start()
        for group in (peers, reversed(peers)):
            exchange(*group)
            for peer in peers:
                check_task(peer, description=body("Beta", "Gamma"))
                note, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                check(note == body("Beta", "Delta"), f"{peer.name}: lost chosen lines: {note}")


def test_line_decision_with_late_edits(server):
    """A new middle line survives review, but a changed disputed line requires a fresh choice."""
    for stale in (False, True):
        with clients(server, "bob", "carol", "dan", "eve") as peers:
            owner, bob, carol, dan, reviewer = peers
            owner.post(checklist(item("entry", "Caption-0", "North-0<br/>Middle<br/>South-0")))
            exchange(*peers)
            for peer in (owner, bob):
                peer.replace_list("Caption-0", "Caption-" + peer.name)
                peer.replace_list("North-0", "North-" + peer.name)
            for peer in (carol, dan):
                peer.replace_list("South-0", "South-" + peer.name)
            for peer in (owner, bob, carol, dan):
                peer.request("POST", SYNC)
            conflict, = reviewer.sync(conflicts=1)["conflicts"]
            check(conflict.get("line_fields") == [1, 3], "wrong note lines offered for review")
            variants = [conflict["base"], *[opt["value"] for opt in conflict["options"]]]
            picks = {key: next(i for i, row in enumerate(variants) if text in row)
                     for key, text in (("content", "Caption-bob"), ("note:1", "North-bob"), ("note:3", "South-dan"))}
            choice = dict(conflict_id=conflict["id"], value="", item_choices=picks)
            if stale:
                dan.replace_list("South-dan", "South-revised")
            else:
                dan.replace_list("Middle", "Updated")
            dan.sync(conflicts=1)
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]),
                                      status=409 if stale else 201)
            if stale:
                check(result["code"] == 4099, "wrong stale review error")
                fresh, = reviewer.sync(conflicts=1)["conflicts"]
                check(any("South-revised" in opt["value"] for opt in fresh["options"]),
                      "revised alternative disappeared")
                continue
            check(not result["conflicts"], "independent note update reopened review")
            reviewer.stop()
            reviewer.start()
            for group in (peers, reversed(peers)):
                exchange(*group)
                for peer in peers:
                    row, = task_entries(peer, peer.task_id)
                    check("Caption-bob" in row and "<p>North-bob<br/>Updated<br/>South-dan</p>" in row,
                          f"{peer.name}: missing selected line or late revision")


def test_staggered_line_agreement(server):
    """Agreement on a disputed line survives an independent addition by either writer."""
    for boundary, offline_adds, has_tail, prepend in (
        ("<br/>", False, True, False), ("</p><p>", True, True, False),
        ("<br/>", True, False, False), ("</p><p>", False, False, False),
        ("<br/>", False, True, True), ("</p><p>", True, True, True),
        ("<br/>", True, False, True), ("</p><p>", False, False, True),
    ):
        with clients(server, "bob", "carol") as peers:
            owner, writer, observer = peers

            def edit(peer, before, after):
                change_task(peer, description=f"<p>{after}</p>")
                peer.replace_list(before, after)

            tail = boundary + "Tail" if has_tail else ""
            original, interim, final = (word + tail for word in ("Original", "Interim", "Final"))
            combined = "Added" + boundary + final if prepend else final + boundary + "Added"
            owner.post(checklist(item("entry", "Review", original)))
            change_task(owner, description=f"<p>{original}</p>")
            exchange(*peers)
            edit(owner, original, interim)
            owner.sync()
            edit(writer, original, combined if offline_adds else final)
            conflicts = writer.sync(conflicts=2)["conflicts"]
            check({row["field"] for row in conflicts} == {"description", "outstanding:entry"},
                  "a stale replacement alone must still require review")
            edit(owner, interim, final if offline_adds else combined)
            owner.sync()
            observer.stop()
            observer.start()
            for order in (reversed(peers), peers):
                exchange(*order)
                for peer in peers:
                    check_task(peer, description=f"<p>{combined}</p>")
                    note, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                    check(note == f"<p>{combined}</p>", f"{peer.name}: incorrect note after agreement: {note}")


def test_notifications_via_parent(server):
    """An addressed notification reaches a device that imported only the overlapping link."""
    for via_parent in (True, False):
        with clients(server, "bob", "carol") as (owner, bob, carol), ExitStack() as stack:
            def sync(peer):
                status = peer.request("POST", SYNC)
                check(not status["conflicts"], "unexpected parent/child conflict")
                for binding in status["bindings"]:
                    check(not binding.get("last_error"), f"{peer.name}: {binding.get('last_error')}")
                return status

            _, folder, _, parent = share_parent_for_notifications(owner, sync)
            # One writer has just one link. The reader uses the other, from a second PC.
            first = carol if via_parent else bob
            first.stop()
            second = Peer(server, owner.root / "second-install", first.name)
            stack.callback(second.stop)
            second.start()
            second.project = second.request("POST", "/projects", {"title": "Parent only"})["id"]
            second.request("POST", "/tasktrace/team/import", dict(link=parent["link"], project_id=second.project))
            local, = second.state["bindings"]
            second.task_id = local["node_tasks"]["shared"]
            writer, reader = (bob, second) if via_parent else (second, carol)
            source, destination = (owner.folder, folder) if via_parent else (folder, owner.folder)
            comments = f"/tasks/{reader.task_id}/comments"
            actions = "/tasktrace/team/notifications/"
            history = "/tasktrace/notifications/history"

            def publish():
                writer.sync()
                sync(owner)
                sync(owner)  # Reverse direction can require a second pass.

            writer.post("<p>Bob report</p>")
            publish()
            notice, = reader.sync()["notifications"]
            direct, = (source / "notifications" / reader.name).glob("*.json")
            event = read_json(direct)["id"]
            row, = reader.request("GET", comments)["items"]
            check("Bob report" in row["comment"], "report missing")
            check(notice["id"] == event and notice["actor"] == writer.name and
                  notice["comment_id"] == row["id"] and notice["task_id"] == reader.task_id and
                  notice["share_id"] == destination.name, "wrong event identity or local target")
            check(not list((destination / "notifications" / reader.name).glob("*.json")),
                  "forwarded report was published a second time")

            # Neither a stale one-way mapping nor a revoked account should suffice.
            path = source / "share-link.json"
            previous = read_json(path)
            write_json(path, dict(previous, notice_links={}))
            check(not reader.sync()["notifications"], "unconfirmed route used")
            write_json(path, previous)
            manifest = read_json(source / "manifest.json")
            revoked = dict(manifest, members=[name for name in manifest["members"] if name != reader.name])
            write_json(source / "manifest.json", revoked)
            check(not reader.sync()["notifications"], "notice shown after membership removal")
            write_json(source / "manifest.json", manifest)
            reader.request("POST", actions + "read", {"ids": [event]})
            reader.stop()
            reader.start()
            notice, = reader.sync()["notifications"]
            check(notice["read"], "lost read receipt after restart")
            reader.request("POST", actions + "delete", {"ids": [event]})
            check(direct.exists() and not reader.sync()["notifications"], "clear affected another installation")
            archived, = reader.request("GET", history)
            check(archived["team"]["comment_id"] == row["id"], "lost archived comment target")
            write_json(source / "manifest.json", revoked)
            check(not reader.request("GET", history), "history ignored source revocation")
            write_json(source / "manifest.json", manifest)

            # Editing the same comment creates one new event. Disabled notifications stay silent.
            path = f"/tasks/{writer.task_id}/comments"
            original, = writer.request("GET", path)["items"]
            writer.request("PUT", f'{path}/{original["id"]}', {"comment": "<p>Correction</p>"},
                           previous=original["comment"])
            publish()
            edited, = reader.sync()["notifications"]
            check(edited["id"] != event and edited["comment_id"] == row["id"] and not edited["read"],
                  "edit was dropped, reattributed or duplicated")
            writer.request("PUT", "/tasktrace/team/configure", {"share_id": source.name, "notify": False})
            writer.post("<p>Silent</p>")
            publish()
            last, = reader.sync()["notifications"]
            check(last["id"] == edited["id"], "silent change created a notice")
            reader.request("POST", "/tasktrace/team/import",
                           dict(link=owner.link if via_parent else parent["link"], project_id=reader.project))
            one, = sync(reader)["notifications"]
            check(one["id"] == edited["id"] and len(reader.request("GET", history)) == 1,
                  "importing original share replayed cleared or duplicate notices")


def test_notice_forwarded_edit(server):
    """Forwarding a discussion edit to an overlapping link must not rename its editor."""
    with clients(server, "bob", "carol") as (owner, member, reader):
        def sync(peer):
            status = peer.request("POST", SYNC)
            for binding in status["bindings"]:
                check(not binding.get("last_error"), f"{peer.name}: {binding.get('last_error')}")
            return status

        share, _, _, parent = share_parent_for_notifications(owner, sync)
        for peer in (reader, member):
            peer.request("POST", "/tasktrace/team/import", dict(link=parent["link"], project_id=peer.project))
        peers = (member, owner, reader)
        actions = "/tasktrace/team/notifications/delete"

        def clear():
            for peer in peers:
                peer.request("POST", actions, {"ids": []})

        def verify(source, text):
            for peer in peers:
                inbox = sync(peer)["notifications"]
                check(len(inbox) == int(source is not peer),
                      f"{peer.name}: wrong notices for {text}: {[(n['actor'], n['task_id']) for n in inbox]}")
                if not inbox:
                    continue
                notice, = inbox
                check(notice["actor"] == source.name and notice.get("comment_id"), "wrong editor or target")
                rows = peer.request("GET", f"/tasks/{notice['task_id']}/comments")["items"]
                row, = [r for r in rows if r["id"] == notice["comment_id"]]
                check(text in row["comment"], "notification did not link to the local edit")
            clear()

        def edit(peer, task_id, text):
            path = f"/tasks/{task_id}/comments"
            row, = peer.request("GET", path)["items"]
            peer.request("PUT", f'{path}/{row["id"]}', {"comment": f"<p>{text}</p>"}, previous=row["comment"])

        member.post("<p>Original</p>")
        for peer in peers:
            sync(peer)
        verify(member, "Original")

        # Import via the child link, then publish through the parent.
        change_task(owner, description="<p>Update before failed save</p>")
        with (owner.data / "team-sync.json").open("rb"):
            owner.request("POST", SYNC, status=500)
        edit(member, member.task_id, "Member correction")
        for peer in peers:
            sync(peer)
        verify(member, "Member correction")

        # A change arriving on the second link needs to survive a restart
        # before the first link has a chance to publish the imported change.
        copied, = [b for b in member.state["bindings"] if b["share_id"] == share]
        edit(member, copied["node_tasks"]["shared"], "Reverse link")
        sync(member)
        sync(owner)
        owner.stop()
        owner.start()
        sync(owner)
        verify(member, "Reverse link")

        # The owner can still make an independent, legitimate correction.
        edit(owner, owner.task_id, "Owner correction")
        sync(owner)
        verify(owner, "Owner correction")
        check(not any(b.get("imported_notices") for b in owner.state["bindings"]), "obsolete receipt")


def test_agree_after_task_completion(server):
    """An edit made from the shared version can agree with a previously offline writer."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        change_task(owner, status="hold", percent_done=0.4)
        owner.sync()
        change_task(writer, status="done", percent_done=0.75, title="Offline title")
        rows = writer.sync(conflicts=2)["conflicts"]
        check({row["field"] for row in rows} == {"status", "percent_done"}, "expected two disagreements")
        change_task(owner, status="done", percent_done=0.75)
        owner.sync()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="Offline title", status="done", done=True, percent_done=0.75)
        change_task(observer, status="to-do", percent_done=0)
        exchange(*peers)
        for peer in peers:
            check_task(peer, title="Offline title", status="to-do", done=False, percent_done=0)


def test_overlapping_gallery_uploads(server):
    """Overlapping photo batches keep their order, even across different image tags."""
    images = {k: pixel((45, 52 + 30 * i, 91)) for i, k in enumerate("ZABC")}
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        original = "<p>" + owner.upload(images["Z"]) + "</p>"
        owner.post(checklist(item("empty", "First"), item("existing", "More" + original),
                             item("copy", "Same" + original), item("order", "Order" + original)))
        exchange(*peers)
        for i, peer in enumerate((owner, writer)):
            before = peer.current_list()["comment"]
            base, = set(re.findall(r"<p><img[^>]*></p>", before))
            tags = {k: peer.upload(images[k]) for k in "ABC"}

            def batch(keys, caption=False):
                group = ""
                for key in keys:
                    tag = tags[key]
                    if caption:
                        tag = tag.replace("<img ", f'<img alt="{peer.name}" ')
                    group += tag if caption and i else "<p>" + tag + "</p>"
                return group

            peer.replace_list(before, checklist(
                item("empty", "First" + batch(("AC", "ABC")[i])),
                item("existing", "More" + base + batch(("AB", "BC")[i])),
                item("copy", "Same" + base + batch("AB", True)),
                item("order", "Order" + base + batch(("AB", "BA")[i])),
            ))
        reader.replace_list("More", "Renamed")
        owner.sync()
        writer.stop()
        writer.start()
        writer.sync(conflicts=1)
        conflict, = reader.sync(conflicts=1)["conflicts"]
        check(conflict["field"] == "outstanding:order", "review only the reversed photo order")
        a, b = (hashlib.sha256(images[k]).hexdigest() for k in "AB")
        choices = [option["value"] for option in conflict["options"]]
        check(len(choices) == 2 and all(a in value and b in value for value in choices),
              "missing the two photo orders")
        chosen, = [value for value in choices if value.index(b) < value.index(a)]
        resolve_choice(reader, conflict, chosen)
        for _ in range(2):
            exchange(*reversed(peers))
            for peer in peers:
                body = peer.current_list()["comment"]
                check("Renamed" in body and "More" not in body, f"{peer.name}: lost the rename")
                for key, expected in {"empty": "ABC", "existing": "ZABC", "copy": "ZAB", "order": "ZBA"}.items():
                    row, = re.findall(f'<li [^>]*data-id="{key}"[^>]*>.*?</li>', body, re.S)
                    tags = re.findall(r"<img\b[^>]*>", row)
                    check(len(tags) == len(expected), f"{peer.name}: wrong number of photos in {key}")
                    for tag, photo in zip(tags, expected):
                        peer.check_image(tag, images[photo])
                    if key == "copy":
                        check(row.count('alt="alice"') == 2, "replaced the published image tags")


def test_staggered_line_edits(server):
    """A peer on a newer baseline contributes independently to an unresolved review."""
    for seq, stale in enumerate((True, False, False, True)):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, writer, late, reviewer = peers
            def edit(peer, before, after):
                change_task(peer, description=f"<p>{after}</p>")
                peer.replace_list(before, after)

            old, first, second = (v + "<br/>Tail" for v in ("Old", "First", "Second"))
            change_task(owner, description=f"<p>{old}</p>")
            owner.post(checklist(item("entry", "Review", old)))
            exchange(*peers)
            edit(owner, old, first)
            exchange(owner, late)
            edit(writer, old, second)
            writer.sync(conflicts=2)
            if stale:
                initial = reviewer.sync(conflicts=2)["conflicts"]

            def modify(value):
                return (value + "<br/>Added", "Added<br/>" + value,
                        value.replace("Tail", "Revised"), value.replace("<br/>Tail", ""))[seq]

            edit(late, first, modify(first))
            current = late.sync(conflicts=2)["conflicts"]
            for row in current:
                values = [option["value"] for option in row["options"]]
                for version in (first, second):
                    check(len(values) == 2 and sum(f"<p>{modify(version)}</p>" in v for v in values) == 1,
                          f"staggered edit {seq}: incorrect choices {values}")
            choices = []
            for row in initial if stale else reviewer.sync(conflicts=2)["conflicts"]:
                word = "First" if row["field"] == "description" else "Second"
                value, = [o["value"] for o in row["options"] if word in o["value"]]
                choices.append(dict(conflict_id=row["id"], value=value))
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            check(not result["conflicts"], "independent edit blocked review")
            late.stop()
            late.start()
            for order in (reversed(peers), peers):
                exchange(*order)
                for peer in peers:
                    check_task(peer, description=f"<p>{modify(first)}</p>")
                    note, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                    check(note == f"<p>{modify(second)}</p>", f"{peer.name}: independent note edit lost: {note}")


def test_changed_line_with_photo(server):
    """An extra line must not turn an independent caption edit and image into competing versions."""
    for photo_first in (True, False):
        with clients(server, "bob", "carol") as peers:
            owner, writer, late = peers
            old = "Caption<br/>Tail"
            owner.post(checklist(item("entry", "Review", old)))
            exchange(*peers)
            png = pixel((146, 191, 119))
            img = owner.upload(png)
            owner.replace_list("Caption", "Caption" + img)
            writer.replace_list(old, "Updated<br/>Tail<br/>More")
            late.replace_list(old, "Intro<br/>" + old)
            first, second = (owner, writer) if photo_first else (writer, owner)
            first.sync()
            second.sync()
            late.stop()
            late.start()
            for order in (peers, reversed(peers)):
                exchange(*order)
                for peer in peers:
                    body, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                    check(re.sub(r"<img\b[^>]*>", "@", body) == "<p>Intro<br/>Updated@<br/>Tail<br/>More</p>",
                          f"{peer.name}: wrong caption or missing picture: {body}")
                    peer.check_image(body, png)


def test_staggered_agreement(server):
    """Matching explicit edits supersede the previous shared copy, even from different baselines."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, observer = peers
        owner.post(checklist(item("entry", "Original title", "Original note")))
        change_task(owner, description="<p>Original text</p>")
        exchange(*peers)

        def write_variant(peer, old, new):
            change_task(peer, title=new, description=f"<p>{new} text</p>")
            peer.replace_list(old, new)

        write_variant(owner, "Original", "Interim")
        owner.sync()
        write_variant(writer, "Original", "Final")
        conflicts = writer.sync(conflicts=3)["conflicts"]
        check({row["field"] for row in conflicts} == {"title", "description", "outstanding:entry"},
              "an offline save must not overwrite the published value")
        write_variant(owner, "Interim", "Final")
        owner.sync()
        observer.stop()
        observer.start()
        for order in (peers, reversed(peers)):
            exchange(*order)
            for peer in peers:
                check_task(peer, title="Final", description="<p>Final text</p>")
                row = peer.current_list()["comment"]
                check("Final title" in row and "Final note" in row, f"{peer.name}: wrong item after agreement")


def test_shared_edge_lines(server):
    """Separate append and prepend operations survive late edits to the middle."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        original = "Start<br/>Middle<br/>End"
        change_task(owner, description=f"<p>{original}</p>")
        owner.post(checklist(item("entry", "Review", original)))
        exchange(*peers)
        pictures = {}
        for peer in (writer, owner):
            image = pictures[peer.name] = pixel((27, 14, 101 if peer is owner else 69))
            updated = f"Start-{peer.name}<br/>{original}<br/>End-{peer.name}" + peer.upload(image)
            change_task(peer, description=f"<p>{updated}</p>")
            peer.replace_list(original, updated)
        updated = original.replace("Middle", "Edited") + "<br/>Last"
        change_task(late, description=f"<p>{updated}</p>")
        late.replace_list(original, updated)
        writer.sync()
        owner.sync()
        late.stop()
        late.start()
        for group in (peers, reversed(peers)):
            exchange(*group)
            for peer in peers:
                description = peer.request("GET", f"/tasks/{peer.task_id}")["description"]
                note, = re.findall(r"<aside[^>]*>(.*?)</aside>", peer.current_list()["comment"], re.S)
                for body in (description, note):
                    expected = "<p>Start-bob<br/>Start-alice<br/>Start<br/>Edited<br/>End<br/>End-bob@<br/>End-alice@<br/>Last</p>"
                    check(re.sub(r"<img\b[^>]*>", "@", body) == expected,
                          f"{peer.name}: lost or reordered added lines: {body[:220]}")
                    for tag, name in zip(re.findall(r"<img\b[^>]*>", body), ("bob", "alice")):
                        peer.check_image(tag, pictures[name])


def test_review_shared_line_insertions(server):
    """A third writer appending a line never competes for another writer's original line."""
    for stale in (False, True):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, writer, late, reviewer = peers
            original = "Original<br/>Tail"
            change_task(owner, description=f"<p>{original}</p>")
            owner.post(checklist(item("entry", "Review", original)))
            exchange(*peers)
            for peer, text in ((owner, "First<br/>Tail"), (writer, "Second<br/>Tail"), (late, original + "<br/>Extra")):
                change_task(peer, description=f"<p>{text}</p>")
                peer.replace_list(original, text)
            owner.sync()
            writer.sync(conflicts=2)
            if stale:
                initial = reviewer.sync(conflicts=2)["conflicts"]
            late.sync(conflicts=2)
            choices = []
            for conflict in initial if stale else reviewer.sync(conflicts=2)["conflicts"]:
                values = [option["value"] for option in conflict["options"]]
                check(len(values) == 2 and all(("Extra" in value) != stale for value in values),
                      f"append presented as a competing choice: {values}")
                selected = "First" if conflict["field"] == "description" else "Second"
                value, = [value for value in values if selected in value]
                choices.append(dict(conflict_id=conflict["id"], value=value))
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            check(not result["conflicts"], "new line kept a resolved review open")
            reviewer.stop()
            reviewer.start()
            for group in (peers, reversed(peers)):
                exchange(*group)
                for peer in peers:
                    check_task(peer, description="<p>First<br/>Tail<br/>Extra</p>")
                    body = peer.current_list()["comment"]
                    check("<p>Second<br/>Tail<br/>Extra</p>" in body and body.count("Extra") == 1,
                          f"{peer.name}: resolved note lost the other writer's extra line")


def test_stale_description_lines(server):
    """Revising a contested line still invalidates the review, even with the same contributors."""
    for replace in (False, True):
        with clients(server, "bob", "carol", "eve") as peers:
            owner, writer, other, reviewer = peers

            def edit(peer, first):
                change_task(peer, description=f"<p>{first}<br/>Tail</p>")

            edit(owner, "Old")
            exchange(*peers)
            edit(owner, "One")
            edit(writer, "Two")
            owner.sync()
            writer.sync(conflicts=1)
            old, = reviewer.sync(conflicts=1)["conflicts"]
            choice = dict(conflict_id=old["id"], value="<p>Two<br/>Tail</p>")
            third = writer if replace else other
            edit(third, "Three")
            third.sync(conflicts=1)
            failure = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]), status=409)
            check(failure.get("code") == 4099, "stale review should be rejected")
            current, = reviewer.sync(conflicts=1)["conflicts"]
            values = {v["value"] for v in current["options"]}
            expected = {"<p>One<br/>Tail</p>", "<p>Three<br/>Tail</p>"}
            if not replace:
                expected.add("<p>Two<br/>Tail</p>")
            check(values == expected, f"wrong disputed versions {values} expected {expected}")
            resolve_choice(reviewer, current, "<p>Three<br/>Tail</p>")
            reviewer.stop()
            reviewer.start()
            for group in (peers, reversed(peers)):
                exchange(*group)
                for peer in peers:
                    check_task(peer, description="<p>Three<br/>Tail</p>")


def test_daily_edge_lines(server):
    """Added lines from each contributor stay in revision order, without repeating the original."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        original = "A0<br/>B0"
        save_reviewed_revision(writer, writer, 20, "base", original)
        exchange(*peers)
        for i, peer in enumerate(peers, 1):
            save_reviewed_revision(peer, writer, 20, peer.name, f"C{i}<br/>{original}<br/>D{i}", ("base",))
        exchange(owner, writer)
        late.stop()
        late.start()
        for group in (peers, reversed(peers)):
            exchange(*group)
            check_daily_projection(peers, writer, {20: "C1 C2 C3 A0 B0 D1 D2 D3"}, 4)


def test_agree_after_item_recheck(server):
    """When writers now agree, stale checkboxes and percentages need no review."""
    start = "2026-12-18T07:00:00.000Z"
    offline = "2026-12-18T08:00:00.000Z"
    fresh = "2026-12-18T09:00:00.000Z"

    def toggle(peer, stamp=None):
        row = peer.current_list()["comment"]
        updated = re.sub(' data-done="[^"]*"| data-completed-at="[^"]*"', "", row)
        if stamp:
            updated = updated.replace('data-id="entry"', f'data-id="entry" data-done="true" data-completed-at="{stamp}"')
        peer.replace_list(row, updated)

    for published in ("open", "checked"):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            entry = item("entry", "Heading", "Initial memo").replace('data-progress="0"', 'data-progress="40"')
            owner.post(checklist(entry.replace('data-done="false"', f'data-done="true" data-completed-at="{start}"')))
            exchange(*peers)
            toggle(owner)
            if published == "checked":
                toggle(owner, fresh)
            else:
                owner.replace_list('data-progress="40"', 'data-progress="60"')
            owner.sync()
            toggle(writer)
            writer.replace_list("Initial memo", "Offline note")
            writer.replace_list('data-progress="40"', 'data-progress="75"')
            if published == "open":
                toggle(writer, offline)
            writer.sync(conflicts=1)
            if published == "open":
                toggle(owner, fresh)
                owner.replace_list('data-progress="60"', 'data-progress="75"')
                owner.sync()
            else:
                toggle(other)
                toggle(other, offline)
                conflict, = other.sync(conflicts=1)["conflicts"]
                choices = [option["value"] for option in conflict["options"]]
                check(len(choices) == 2 and all(offline not in v for v in choices), "duplicate checked choice")
                selected, = [v for v in choices if fresh in v]
                resolve_choice(other, conflict, selected)
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    row = peer.current_list()["comment"]
                    check(fresh in row and 'data-progress="75"' in row and "Offline note" in row,
                          f"{published} {peer.name}: lost a recheck, percentage or note")
            toggle(owner)
            owner.replace_list('data-progress="75"', 'data-progress="0"')
            exchange(*peers)
            for peer in peers:
                row = peer.current_list()["comment"]
                check("data-completed-at" not in row and 'data-progress="0"' in row and "Offline note" in row,
                      f"{peer.name}: an accepted edit resurfaced")


def test_undo_first_gallery(server):
    """Undo an initial upload after merging another writer's first pictures and later rename."""
    with clients(server, "bob") as peers:
        owner, writer = peers
        owner.post(checklist(item("body", "Original"), item("memo", "Details"), item("keep", "Neighbor")))
        exchange(*peers)
        pictures = [pixel((35, 11 + n * 31, 78)) for n in range(4)]
        for i, peer in enumerate(peers):
            left, right = (peer.upload(png) for png in pictures[2 * i:2 * i + 2])
            draft = checklist(item("body", "Original<p>" + left + "</p>"),
                              item("memo", "Details", right), item("keep", "Neighbor"))
            peer.replace_list(peer.current_list()["comment"], draft, undo=peer is owner)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        writer.replace_list("Original", "Renamed")
        exchange(*reversed(peers))
        check(owner.current_list()["comment"].count("<img") == 4, "missing first upload before undo")
        owner.request("POST", "/tasktrace/undo", {"id": step})
        owner.stop()
        owner.start()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                body = peer.current_list()["comment"]
                check("Renamed" in body and "Neighbor" in body, f"{peer.name}: lost rename or neighbor")
                title, note = body.split("<aside")
                peer.check_image(title, pictures[2])
                peer.check_image(note, pictures[3])


def test_shared_item_opaque_reminders(server):
    """A title or note merge cannot turn an invalid weekday into Sunday or change a snooze key."""
    import html

    weekly = dict(weekdays=[1, 3, 5], startDate="2030-01-07", endDate="2030-03-31", time="09:00")
    stamp = "2030-01-07T01:00:00Z"
    rows = [
        ("weekday", stamp, json.dumps(dict(weekly, weekdays=[1, 3, None]))),
        ("clocks", stamp, json.dumps(dict(weekly, times=None))),
        ("precise", "2030-01-07T01:00:00.1234567894Z", ""),
    ]

    def entry(key, when, rule):
        attrs = f' data-reminder="{when}"'
        if rule:
            attrs += f' data-reminder-repeat="{html.escape(rule)}"'
        return item(key, "Title", "Note").replace('data-id=', attrs + ' data-id=')

    with clients(server, "bob") as peers:
        owner, writer = peers
        owner.post(checklist(*(entry(*row) for row in rows)))
        exchange(*peers)
        owner.replace_list("Title", "Renamed")
        writer.replace_list("Note", "Updated")
        owner.sync()
        writer.sync()
        exchange(*peers)
        for peer in peers:
            body = peer.current_list()["comment"]
            for key, stamp, rule in rows:
                row, = [value for value in re.findall(r"<li [^>]*>.*?</li>", body, re.S) if f'data-id="{key}"' in value]
                check("Renamed" in row and "Updated" in row, f"{peer.name}: lost edits on {key}")
                check(f'data-reminder="{stamp}"' in row, f"{peer.name}: changed instant on {key}")
                repeats = re.findall('data-reminder-repeat="([^"]*)"', row)
                check([html.unescape(r) for r in repeats] == ([rule] if rule else []),
                      f"{peer.name}: rewrote unsupported rule on {key}")


def test_shared_line_changes(server):
    """Three separate saves edit, insert and remove lines of one task and its note."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, offline = peers
        old = "First<br/>Middle<br/>Last"
        new = "Revised<br/>Last<br/>Next"
        change_task(owner, description=f"<p>{old}</p>")
        owner.post(checklist(item("entry", "Review", old)))
        exchange(*peers)
        for peer, updated in ((owner, old.replace("First", "Revised")), (writer, old + "<br/>Next"),
                              (offline, old.replace("Middle<br/>", ""))):
            change_task(peer, description=f"<p>{updated}</p>")
            peer.replace_list(old, updated)
        exchange(owner, writer)
        offline.stop()
        offline.start()
        for group in (peers, reversed(peers)):
            exchange(*group)
            for peer in peers:
                check_task(peer, description=f"<p>{new}</p>")
                html = peer.current_list()["comment"]
                check(f"<p>{new}</p>" in html and "First" not in html and "Middle" not in html,
                      f"{peer.name}: note was duplicated or a deleted line came back")


def test_shared_daily_insertions(server):
    """Daily editor history stays intact when a new paragraph is next to another edit."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        cases = {
            11: ("A0 B0", "A0 B0 C0", "A0 B1 C0", "A1 B0", "A1 B1 C0"),
            12: ("A0 B0", "C0 A0 B0", "C0 A1 B0", "A0 B1", "C0 A1 B1"),
            13: ("A0 B0", "A0 C0 B0", "A1 C0 B0", "A0 B1", "A1 C0 B1"),
            14: ("A0<br/>B0<br/>C0", "A0<br/>B0<br/>C0<br/>D0", "A1<br/>B0<br/>C0", "A0<br/>C0", "A1 C0 D0"),
        }
        for day, values in cases.items():
            save_reviewed_revision(writer, writer, day, "base", values[0])
        exchange(*peers)
        for i, peer in enumerate(peers, 1):
            for day, values in cases.items():
                save_reviewed_revision(peer, writer, day, peer.name, values[i], ("base",))
        exchange(writer, owner)
        late.stop()
        late.start()
        expected = {day: values[-1] for day, values in cases.items()}
        for group in (peers, reversed(peers)):
            exchange(*group)
            check_daily_projection(peers, writer, expected, 4 * len(cases))


def test_shared_discussion_insertions(server):
    """A matching insertion next to a changed paragraph occurs only once."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, _ = peers
        cases = [
            ("append", "AB", "ABC", "AXC", "AXC"),
            ("prepend", "AB", "CAB", "CYB", "CYB"),
            ("middle", "AB", "AXB", "YXB", "YXB"),
            ("both", "A", "CAD", "CXD", "CXD"),
            ("repeat", "AB", "ABC", "AXCC", "AXCC"),
            ("separate", "AB", "CAB", "AXC", "CAXC"),
        ]

        def paragraphs(label, text):
            return f"<p>{label}</p>" + "".join(f"<p>{letter}</p>" for letter in text)

        for label, initial, *_ in cases:
            writer.post(paragraphs(label, initial))
        exchange(*peers)
        for peer, column in ((owner, 2), (writer, 3)):
            rows = peer.rows()
            for case in cases:
                label = case[0]
                row, = [r for r in rows if f"<p>{label}</p>" in r["comment"]]
                peer.request("PUT", f'{peer.comments}/{row["id"]}', {"comment": paragraphs(label, case[column])},
                             previous=row["comment"])
        owner.sync()
        writer.sync()
        expected = sorted(paragraphs(case[0], case[-1]) for case in cases)
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                visible = sorted(body.split("<!--tasktrace-team:", 1)[0] for body in peer.history())
                check(visible == expected, f"{peer.name}: missing or duplicated paragraph: {visible}")


def test_edited_progress_deleted_reference(server):
    """When the source returns after a revision, every copy of the quote should relink."""
    with clients(server, "bob", "carol") as peers:
        owner, editor, reader = peers
        for peer in (editor, reader):
            peer.post(progress(peer.name, "Decoy"))
        reader.post(progress(reader.name, "Another decoy").replace("2026-12-10", "2026-12-09"))

        def find(peer, key):
            row, = [r for r in peer.rows() if reviewed_daily_key(r) == key]
            return row

        def save(peer, key, parent="", quote=""):
            prior = find(peer, parent)["comment"] if parent else ""
            if parent:
                quote, = re.findall(r"<blockquote .*?</blockquote>", prior, re.S)
            metadata = dict(id=key, author=owner.name, editor=peer.name)
            marker = base64.urlsafe_b64encode(json.dumps(metadata).encode()).decode().rstrip("=")
            heading = f'<h3 data-tasktrace-team-merged="{parent}">每日进展 · 2026-12-11</h3>'
            text = f"{heading}<p>{key}</p>{quote}<!--tasktrace-team:{marker}-->"
            peer.request("POST", peer.comments, {"comment": text}, previous=prior, status=201)

        owner.post(progress(owner.name, "Source"))
        source, = owner.rows()
        source_key = reviewed_daily_key(source)
        sid = source["id"]
        check(editor.rows()[0]["id"] == sid, "source ID must match an unrelated local row")
        ref = (f'<blockquote data-tasktrace-reference="1" data-reference-id="r{"a" * 32}" '
               f'data-task-id="{owner.task_id}" data-date="2026-12-10" data-comment-ids="{sid}">'
               f'<p><strong>引用 2026-12-10 的进展</strong> <a href="/tasks/{owner.task_id}#comment-{sid}">'
               f'查看原记录</a></p><div data-tasktrace-reference-content="1"><p>Source</p></div></blockquote>')
        save(owner, "Initial", quote=ref)
        exchange(*peers)
        owner.request("DELETE", f"{owner.comments}/{sid}", previous=source["comment"], undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        owner.sync()
        exchange(*peers)
        for peer in peers:
            check('data-tasktrace-source-missing="1"' in find(peer, "Initial")["comment"], "expected missing")
        save(editor, "Bob", "Initial")
        save(reader, "Carol", "Initial")
        exchange(*peers)
        keys = ("Initial", "Bob", "Carol")
        clocks = {}
        for peer in peers:
            for key in keys:
                row = find(peer, key)
                clocks[peer.name, key] = row["updated"]
                check('data-tasktrace-source-missing="1"' in row["comment"] and "#comment-" not in row["comment"],
                      f"{peer.name}: {key} linked to a stale local comment")
        editor.stop()
        editor.start()
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        exchange(*reversed(peers))
        for peer in peers:
            restored = find(peer, source_key)
            href = f'href="/tasks/{peer.task_id}#comment-{restored["id"]}"'
            for key in keys:
                row = find(peer, key)
                body = row["comment"]
                check(body.count(href) == 1 and f'data-comment-ids="{restored["id"]}"' in body and
                      'data-tasktrace-source-missing' not in body, f"{peer.name}: {key} missing restored link {href}")
                check(body.count("Source") == 1, "changed the snapshot")
                check(row["updated"] == clocks[peer.name, key], f"{peer.name}: relinking {key} changed edit time")


def test_attachment_before_first_download(server):
    """Only the sender can still map these URLs when it reconnects before everyone else."""
    image, unused, other = (pixel(rgb) for rgb in ((23, 14, 29), (62, 22, 5), (5, 9, 81)))
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        picture = writer.upload(image)
        extra = writer.upload(unused)
        writer.post(progress(writer.name, "Only copy " + picture))
        writer.sync()
        owner.upload(other)
        for tag, expected in ((picture, image), (extra, unused)):
            writer.request("DELETE", writer.check_image(tag, expected))
        unavailable = owner.folder.with_name("offline")
        owner.folder.rename(unavailable)
        try:
            writer.sync(offline=True)
            writer.stop()
            writer.start()
        finally:
            unavailable.rename(owner.folder)
        writer.sync()
        writer.check_image(writer.history()[0], image)
        exchange(owner, reader, writer)
        for peer in peers:
            peer.check_image(peer.history()[0], image)
            files = peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]
            contents = [peer.request("GET", f'/tasks/{peer.task_id}/attachments/{f["id"]}') for f in files]
            check(len(files) == 2 and set(contents) == {image, other},
                  f"{peer.name}: missing same-name attachment or revived an unused file")


def test_deleted_historical_picture(server):
    """Images retained only in a superseded daily revision must stay removed locally."""
    image = pixel((16, 29, 189))
    with clients(server, "bob") as (owner, writer):
        picture = writer.upload(image)
        writer.post(progress(writer.name, "Original " + picture))
        exchange(owner, writer)
        first, = writer.rows()
        label = reviewed_daily_key(first)
        revised = progress(writer.name, "Text only").replace("<h3>", f'<h3 data-tasktrace-team-merged="{label}">')
        writer.request("POST", writer.comments, {"comment": revised}, previous=first["comment"])
        writer.request("DELETE", writer.check_image(first["comment"], image))
        exchange(writer, owner)
        check(not writer.request("GET", f"/tasks/{writer.task_id}").get("attachments"),
              "a picture referenced only by an old daily revision was restored")
        current, = [row for row in writer.rows() if "Text only" in row["comment"]]
        writer.request("DELETE", f'{writer.comments}/{current["id"]}', previous=current["comment"])
        writer.stop()
        writer.start()
        exchange(writer, owner)
        check(writer.rows()[0].get("progress_archived"), "the old revision was not archived")
        check(not writer.request("GET", f"/tasks/{writer.task_id}").get("attachments"),
              "an archived revision restored a deleted picture")


def test_concurrent_daily_inline_changes(server):
    """Edit the same author's paragraph from two PCs before either sees the other."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, _ = peers
        original = pixel((27, 16, 97))
        added = pixel((131, 67, 244))
        first = writer.upload(original)
        cases = [
            ("Head<br>First<br>Last<br>Tail", "First", "Open", "Last", "Close", "Head  \nOpen  \nClose  \nTail"),
            ("A<br><br>B", "A", "Left", "B", "Right", "Left\n\nRight"),
            ("First<br>Last", "First", "Revised", "Last", "Last<br>Next", "Revised  \nLast  \nNext"),
            ("First<br>Last", "First", "Revised", "Last", "@extra<br>Last", "Revised  \n@extra  \nLast"),
            ("Title@pic", "Title", "New title", "@pic", "", "New title"),
            ("Start@picEnd", "Start", "Begin", "End", "Finish", "Begin@picFinish"),
            ("Caption@pic", "Caption", "Corrected", "@pic", "@pic@extra", "Corrected@pic@extra"),
        ]

        def save(peer, day, body, key, parent="", previous=""):
            meta = {"id": key, "author": writer.name, "editor": peer.name}
            marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
            text = (f'<h3 data-tasktrace-team-merged="{parent}">每日进展 · 2026-12-{day:02}</h3>'
                    f'<p>{body}</p><!--tasktrace-team:{marker}-->')
            peer.request("POST", peer.comments, {"comment": text}, previous=previous)

        for day, (base, *_) in enumerate(cases, 1):
            save(writer, day, base.replace("@pic", first), f"base-{day}")
        exchange(*peers)
        for peer, field in ((owner, 1), (writer, 3)):
            originals = peer.history()
            image = re.search("<img[^>]+>", "".join(originals))[0]
            extra = writer.upload(added) if peer is writer else ""
            for day, case in enumerate(cases, 1):
                body = case[0].replace(case[field], case[field + 1]).replace("@pic", image).replace("@extra", extra)
                previous, = [text for text in originals if f"2026-12-{day:02}" in text]
                save(peer, day, body, f"edit-{field}-{day}", f"base-{day}", previous)

        def verify():
            for peer in peers:
                check(len(peer.rows()) == len(cases) * 3, f"{peer.name}: branch history changed")
                md = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
                for raw, tag in ((original, "@pic"), (added, "@extra")):
                    md = md.replace("![](data:image/png;base64," + base64.b64encode(raw).decode() + ")", tag)
                for day, case in enumerate(cases, 1):
                    heading = f"2026-12-{day:02} · {writer.name}**"
                    check(md.count(heading) == 1, f"{peer.name}: duplicate or missing progress on day {day}")
                    section = md.split(heading)[1].split("**2026-12-")[0].split("## Child")[0].strip()
                    check(section == case[-1], f"{peer.name}: day {day} merged incorrectly: {section[:120]!r}")

        exchange(*peers)
        verify()
        owner.stop()
        owner.start()
        exchange(*reversed(peers))
        verify()


def test_note_changes_during_review(server):
    """Keep late, independent edits while deciding between competing pictures."""
    images = {k: pixel((30 + i * 25, 145, 86)) for i, k in enumerate("ABCZX")}
    hashes = {hashlib.sha256(v).hexdigest(): k for k, v in images.items()}
    # Initial, Alice, Bob, Carol (after review starts), result choosing Bob.
    cases = {
        "paired-delete": ("MemoZ", "LeftZA", "RightZB", "Memo", "RightB"),
        "other-delete": ("MemoZX", "MemoAX", "MemoBX", "MemoZ", "MemoB"),
        "other-add": ("MemoZ", "MemoA", "MemoB", "MemoZC", "MemoBC"),
        "caption": ("MemoZ", "MemoA", "MemoB", "NewZ", "NewB"),
        "paired-add": ("Memo", "LeftA", "RightB", "MemoC", "RightBC"),
    }

    def draft(tags, version):
        def render(text):
            return "".join(tags.get(ch, ch) for ch in text)
        rows = [item(key, key, render(versions[version])) for key, versions in cases.items()]
        # C is already downloaded on every device and does not require a sync before resolving.
        return checklist(*rows, item("keep", "Keep" + tags["C"]))

    with clients(server, "bob", "carol", "eve") as peers:
        owner, writer, late, reviewer = peers
        owner.post(draft({k: owner.upload(images[k]) for k in "ZXC"}, 0))
        exchange(*peers)
        for index, member in enumerate((owner, writer, late), 1):
            original = member.current_list()["comment"]
            tags = {}
            for tag in re.findall(r"<img\b[^>]*>", original):
                path = re.search(r"/api/v[12](/tasks/\d+/attachments/\d+)", tag)[1]
                tags[hashes[hashlib.sha256(member.request("GET", path)).hexdigest()]] = tag
            if index < 3:
                key = "AB"[index - 1]
                tags[key] = member.upload(images[key])
            else:
                conflicts = reviewer.sync(conflicts=len(cases))["conflicts"]
            member.replace_list(original, draft(tags, index))
            member.sync(conflicts=0 if index == 1 else len(cases))
        choices = []
        for conflict in conflicts:
            selected, = [o["value"] for o in conflict["options"] if o["author"] == writer.name]
            choices.append(dict(conflict_id=conflict["id"], value=selected))
        result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
        check(not result["conflicts"], "independent edits created another dispute")
        reviewer.stop()
        reviewer.start()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                for key, versions in cases.items():
                    note, = re.findall(f'<li [^>]*data-id="{key}"[^>]*>.*?<aside[^>]*><p>(.*?)</p></aside>', html)
                    paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", note)
                    actual = re.sub(r"<[^>]*>", "", note)
                    for path in paths:
                        actual += hashes[hashlib.sha256(peer.request("GET", path)).hexdigest()]
                    check(actual == versions[-1], f"{peer.name}: {key} expected {versions[-1]}, got {actual}")


def test_note_changed_dispute(server):
    """A third replacement or deletion must remain its own unmixed alternative."""
    images = {k: pixel((30 + i * 25, 145, 86)) for i, k in enumerate("ABCZX")}
    with clients(server, "bob", "carol", "eve") as peers:
        owner, writer, late, reviewer = peers
        owner.post(checklist(item("replace", "replace", "Memo" + owner.upload(images["Z"])),
                             item("paired", "paired", "Memo")))
        exchange(*peers)
        for peer, caption, photo in ((owner, "Left", "A"), (writer, "Right", "B"), (late, "Third", None)):
            if peer is late:
                choices = []
                for conflict in reviewer.sync(conflicts=2)["conflicts"]:
                    option, = [o for o in conflict["options"] if o["author"] == writer.name]
                    choices.append(dict(conflict_id=conflict["id"], value=option["value"]))
            original = peer.current_list()["comment"]
            image = peer.upload(images[photo]) if photo else ""
            peer.replace_list(original, checklist(item("replace", "replace", "Memo" + image),
                                                  item("paired", "paired", caption + image)))
            peer.sync(conflicts=0 if peer is owner else 2)
        for choice in choices:
            stale = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]), status=409)
            check(stale["code"] == 4099, "changed dispute must be reviewed")
        for conflict in reviewer.sync(conflicts=2)["conflicts"]:
            options = conflict["options"]
            check(len(options) == 3, "third writer must be an explicit choice")
            late_option, = [o for o in options if o["author"] == late.name]
            check("<img " not in late_option["value"], "a rejected picture appeared on the third choice")


def test_notice_interrupted_delivery(server):
    """A writer rollback cannot redeliver cleared messages to another copy of the recipient."""
    with clients(server, "bob", "carol") as (owner, first, writer):
        other = Peer(server, first.root / "second-device", first.name)
        try:
            other.start()
            other.project = other.request("POST", "/projects", {"title": "Second"})["id"]
            other.import_from(owner)
            other.sync()
            check(first.state["device_id"] != other.state["device_id"], "test needs independent receivers")
            inbox = owner.folder / "notifications"
            blocked = inbox / owner.name
            blocked.parent.mkdir(parents=True, exist_ok=True)
            blocked.write_text("temporary outage at just one recipient", encoding="utf8")
            writer.post("<p>Initial discussion</p>")
            writer.post(progress(writer.name, "Initial report"))
            child = writer.task("New child", writer.task_id)
            writer.request("POST", f"/tasks/{child}/comments", {"comment": progress(writer.name, "First child report")})
            # Windows permits reading the old state but prevents replacing its file.
            with (writer.data / "team-sync.json").open("rb"):
                writer.request("POST", SYNC, status=500)
            delivered = {n["id"] for n in first.sync()["notifications"]}
            check(len(delivered) == 3 and delivered == {n["id"] for n in other.sync()["notifications"]},
                  "initial publication did not reach both devices")
            first.request("POST", "/tasktrace/team/notifications/delete", {"ids": list(delivered)})
            check(not other.sync()["notifications"], "the second receiver still sees the cleared messages")
            other.stop()
            writer.stop()
            blocked.unlink()
            writer.start()
            # The retry must reach the previously unavailable inbox only.
            with (writer.data / "team-sync.json").open("rb"):
                writer.request("POST", SYNC, status=500)
            writer.stop()
            writer.start()
            writer.sync()
            other.start()
            exchange(owner, first, other, writer)
            check({n["id"] for n in owner.sync()["notifications"]} == delivered, "failed inbox did not recover")
            check(not other.sync()["notifications"], "a writer retry replayed cleared messages on the second device")
            check(not list((inbox / first.name).glob("*.json")), "cleared inbox files were recreated")
            archived = first.request("GET", "/tasktrace/notifications/history")
            check(len(archived) == 3 and {r["team"]["id"] for r in archived} == delivered, "history changed")
            # Another save and a correction of the same discussion are independent events.
            row, = [r for r in writer.rows() if "Initial discussion" in r["comment"]]
            writer.request("PUT", f'{writer.comments}/{row["id"]}', {"comment": "<p>Corrected discussion</p>"},
                           previous=row["comment"])
            writer.post(progress(writer.name, "Another report"))
            exchange(owner, writer, first, other)
            for peer in (first, other):
                fresh = peer.sync()["notifications"]
                check(len(fresh) == 2 and not delivered.intersection(n["id"] for n in fresh), "lost a later save")
                targets = {r["id"]: r["comment"] for r in peer.rows()}
                bodies = [targets[n["comment_id"]] for n in fresh]
                for label in ("Corrected discussion", "Another report"):
                    check(sum(label in body for body in bodies) == 1, "wrong notification target")
            writer.sync()
            for path in (writer.data / "team-sync-recovery").glob("*.json"):
                check(not read_json(path).get("delivered_notices"), "old delivery receipts were never retired")
        finally:
            other.stop()


def test_notice_same_account_edits(server):
    """Two devices edit the same day and discussion. Notifications point at the reader's own rows."""
    with clients(server, "bob", "carol") as (owner, first, reader):
        second = Peer(server, first.root / "second-device", first.name)
        try:
            second.start()
            second.project = second.request("POST", "/projects", {"title": "Second"})["id"]
            second.import_from(owner)
            second.sync()
            peers = (owner, first, second, reader)

            def key(row):
                raw = re.search(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->", row["comment"])[1]
                return json.loads(base64.urlsafe_b64decode(raw + "==="))["id"]

            def save(peer, label, a, b, previous=""):
                tag = base64.urlsafe_b64encode(json.dumps({"id": label, "author": first.name}).encode()).decode()
                merged = ' data-tasktrace-team-merged="start"' if previous else ""
                body = f'<h3{merged}>每日进展 · 2026-12-16</h3><p>{a}</p><p>{b}</p><!--tasktrace-team:{tag.rstrip("=")}-->'
                peer.request("POST", peer.comments, {"comment": body}, previous=previous)

            save(first, "start", "ALPHA0", "BRAVO0")
            first.post("<p>Left-0</p><p>Right-0</p>")
            exchange(*peers)
            reader.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})

            def revise(peer):
                base, = [r for r in peer.rows() if key(r) == "start"]
                row, = [r for r in peer.rows() if "Left-0" in r["comment"]]
                if peer is first:
                    save(peer, "left", "ALPHA1", "BRAVO0", base["comment"])
                    html = "<p>Left-1</p><p>Right-0</p>"
                else:
                    save(peer, "right", "ALPHA0", "BRAVO1", base["comment"])
                    html = "<p>Left-0</p><p>Right-1</p>"
                peer.request("PUT", f'{peer.comments}/{row["id"]}', {"comment": html}, previous=row["comment"])

            with ThreadPoolExecutor(max_workers=2) as pool:
                list(pool.map(revise, (first, second)))
            exchange(*peers)
            rows = {r["id"]: r for r in reader.rows()}
            notices = reader.sync()["notifications"]
            check(len(notices) == len({n["id"] for n in notices}) == 4, "duplicated or lost a device edit")
            labels = []
            for notice in notices:
                row = rows[notice["comment_id"]]
                label = key(row)
                check(notice["actor"] == first.name and notice["task_id"] == reader.task_id
                      and notice["shared_comment_id"] == label, "notice pointed to another edit")
                if label in ("left", "right"):
                    labels.append(label)
                else:
                    check("<p>Left-1</p><p>Right-1</p>" in row["comment"], "wrong merged discussion")
            check(sorted(labels) == ["left", "right"], "both reports targeted the same revision")
            text = reader.request("GET", f"/tasks/{reader.task_id}/markdown")["markdown"]
            check(re.findall(r"(?:ALPHA|BRAVO)\d+", text) == ["ALPHA1", "BRAVO1"], "incorrect final daily view")
            reader.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})
            second.stop()
            second.start()
            exchange(*peers)
            check(not reader.sync()["notifications"], "restart replayed a cleared edit")
            check(len(reader.request("GET", "/tasktrace/notifications/history")) == 6, "history changed")
            check(not first.sync()["notifications"] and not second.sync()["notifications"], "notified own device")
        finally:
            second.stop()


def test_parallel_reorder_undo(server):
    """Two disjoint drags and a third writer's edit survive either publication order."""
    def reorder(peer, key, before, undo=False):
        peer.request("POST", f"/tasks/{peer.task_id}/outstanding/move",
                     dict(item_id=key, target_task_id=peer.task_id, before_item_id=before), undo=undo)

    def verify(peers, expected):
        for peer in peers:
            text = peer.current_list()["comment"]
            check(re.findall(r'data-id="([^"]+)"', text) == list(expected), "lost a reorder on " + peer.name)
            check(text.count("item-third") == 1, "reorder overwrote an independent edit")

    for reverse in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, writer, other = peers
            owner.post(checklist(*(item(key, "item-" + key) for key in "abcdefg")))
            exchange(*peers)
            reorder(owner, "b", "a", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            reorder(writer, "e", "d")
            other.replace_list("item-c", "item-third")
            for peer in reversed(peers) if reverse else peers:
                peer.sync()
            exchange(*peers)
            verify(peers, "bacedfg")
            owner.request("POST", "/tasktrace/undo", {"id": step})
            for _ in range(2):
                exchange(*peers)
                verify(peers, "abcedfg")


def test_undo_unpublished_transfer_after_edit(server):
    """A remaining activity at an intermediate stop must keep the item's visibility rules."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, limited = peers
        image = pixel((27, 89, 88))
        owner.post(checklist(item("entry", "Private title", "Private note" + owner.upload(image))))
        owner.sync()
        change_access(owner, limited, "root/outstanding/entry", False, readable=False)
        exchange(*peers)
        root, child = writer.task_id, node_id(writer, "child")
        transfer(writer, root, child, undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        writer.task_id = child
        writer.replace_list("Private note", "Another private edit")
        writer.task_id = root
        writer.request("POST", "/tasktrace/undo", {"id": step})
        for _ in range(2):
            exchange(*peers)
            for peer in (writer, owner):
                entry, = task_entries(peer, peer.task_id)
                check("Another private edit" in entry, "undo lost an edit")
                peer.check_image(entry, image)
                check(not task_entries(peer, node_id(peer, "child")), "left a duplicate")
            for key in ("root", "child"):
                task = node_id(limited, key)
                rows = limited.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
                check(not any("private" in row["comment"].lower() for row in rows), "hidden history became visible")
                check(not limited.request("GET", f"/tasks/{task}").get("attachments"), "hidden image became visible")


def test_undo_transfer_after_sync(server):
    """Undo a transfer after new source, destination and moved-item edits, including an image."""
    image = pixel((13, 110, 45))
    for empty in (False, True):
        with clients(server, "bob") as peers:
            owner, writer = peers
            source, target = owner.task_id, node_id(owner, "child")
            entry = item("entry", "Entry", "Note")
            owner.post(checklist(entry) if empty else checklist(entry, item("keep", "Keep")))
            if not empty:
                owner.request("POST", f"/tasks/{target}/comments", {"comment": checklist(item("n", "Neighbor"))})
            exchange(*peers)
            transfer(owner, source, target, undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            exchange(*peers)
            if empty:
                writer.post(checklist(item("extra", "Source update")))
            else:
                writer.replace_list("Keep", "Source update")
            writer.task_id = node_id(writer, "child")
            if empty:
                writer.replace_list("</ul>", item("newrow", "Destination update") + "</ul>")
            else:
                writer.replace_list("Neighbor", "Destination update")
            writer.replace_list("Note", "Edited" + writer.upload(image))
            writer.task_id = node_id(writer, "root")
            exchange(*peers)
            owner.request("POST", "/tasktrace/undo", {"id": step})
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    moved, = task_entries(peer, peer.task_id)
                    check("Edited" in moved and "Source update" in peer.current_list()["comment"], "lost source edit")
                    peer.check_image(moved, image)
                    child = node_id(peer, "child")
                    check(not task_entries(peer, child), "undo left a duplicate")
                    rows = peer.request("GET", f"/tasks/{child}/comments?per_page=100")["items"]
                    check(any(CHECKLIST in r["comment"] and "Destination update" in r["comment"] for r in rows),
                          "undo overwrote a destination edit")


def test_import_after_owner_reparent(server):
    """Late imports should not assemble a cycle from separate edits in two valid trees."""
    def expect_parent(peer, node, expected):
        task = peer.request("GET", f"/tasks/{node_id(peer, node)}")
        parents = [row["id"] for row in (task["related_tasks"] or {}).get("parenttask", [])]
        check(parents == [node_id(peer, expected)], f"{peer.name}: wrong parent for {node}")

    with clients(server, "bob", "carol") as peers:
        owner, member, recipient = peers
        first = node_id(owner, "child")
        second = owner.task("Second", first)
        exchange(*peers)
        mapping = owner.state["bindings"][0]["node_tasks"]
        branch, = [key for key, value in mapping.items() if value == second]

        # The owner swaps root -> first -> second to root -> second -> first.
        # Separate the edits by database seconds to interleave the item clocks.
        move_tree(owner, second, owner.task_id)
        move_tree(owner, first, second)
        time.sleep(1.05 - time.time() % 1)
        member.request("PATCH", f"/tasks/{node_id(member, branch)}", {"is_favorite": True})
        member.sync()
        time.sleep(1.05 - time.time() % 1)
        owner.request("PATCH", f"/tasks/{first}", {"title": "Renamed first"})
        owner.sync()

        fresh = Peer(server, recipient.root / "new-device", recipient.name)
        try:
            fresh.start()
            fresh.project = fresh.request("POST", "/projects", {"title": "Late import"})["id"]
            fresh.import_from(owner)
            exchange(owner, member, fresh)
            expect_parent(fresh, branch, "root")
            expect_parent(fresh, "child", branch)
            expect_parent(member, "child", "root")
            expect_parent(member, branch, "child")
            for peer in (owner, member, fresh):
                task = peer.request("GET", f"/tasks/{node_id(peer, 'child')}")
                check(task["title"] == "Renamed first", "lost a content edit during the move")
        finally:
            fresh.stop()


def test_edit_between_partial_reviews(server):
    """Another decision can disappear from the dialog before this device imports it."""
    for scenario in ("note", "revert", "competing"):
        with clients(server, "bob", "carol") as peers:
            owner, member, reviewer = peers
            owner.post(checklist(item("entry", "Original", "Before"), item("keep", "Neighbor")))
            exchange(*peers)
            for writer in (owner, member):
                change_task(writer, title="Title " + writer.name, description=f"<p>Text {writer.name}</p>")
                writer.replace_list("Original", "Entry " + writer.name)
            owner.sync()
            left = member.sync(conflicts=3)["conflicts"]
            right = reviewer.sync(conflicts=3)["conflicts"]

            def choose(peer, rows, field, selected):
                row, = [c for c in rows if c["field"] == field]
                value, = [opt["value"] for opt in row["options"] if selected in opt["value"]]
                choice = dict(conflict_id=row["id"], value=value)
                body = dict(share_id=row["share_id"], resolutions=[choice])
                return peer.request("POST", RESOLVE, body, status=201)["conflicts"]

            chosen = "Entry bob" if scenario == "revert" else "Entry alice"
            choose(reviewer, right, "outstanding:entry", chosen)
            remaining = choose(member, left, "title", "Title alice")
            check([row["field"] for row in remaining] == ["description"], "already decided row remained")
            member.stop()
            member.start()
            if scenario == "note":
                photo = pixel((154, 42, 70))
                member.replace_list("Before", "Revised" + member.upload(photo))
            else:
                member.replace_list("Entry bob", "Original")
            check(not choose(member, remaining, "description", "Text bob"), "unrelated review did not finish")
            member.stop()
            member.start()
            if scenario == "competing":
                row, = member.sync(conflicts=1)["conflicts"]
                values = [opt["value"] for opt in row["options"]]
                check(row["field"] == "outstanding:entry" and len(values) == 2 and
                      all(any(label in value for value in values) for label in ("Entry alice", "Original")),
                      "reverting the losing title must still compete with the selected one")
                resolve_choice(member, row, next(value for value in values if "Original" in value))
            else:
                member.sync()
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check_task(peer, title="Title alice", description="<p>Text bob</p>")
                    body = peer.current_list()["comment"]
                    check(body.count("Neighbor") == body.count('data-id="entry"') == 1, "lost or duplicated row")
                    if scenario == "note":
                        check("Entry alice" in body and "Revised" in body, "rejected title returned or memo lost")
                        peer.check_image(body, photo)
                    else:
                        check("Original" in body and "Before" in body, "revert disappeared")


def reviewed_daily_key(row):
    tag = re.search(r"<!--tasktrace-team:([A-Za-z0-9_-]+)-->", row["comment"])[1]
    return json.loads(base64.urlsafe_b64decode(tag + "==="))["id"]


def save_reviewed_revision(peer, author, day, label, words, parents=()):
    ids = [f"{parent}-{day}" for parent in parents]
    prior = []
    for row in peer.rows():
        if reviewed_daily_key(row) in ids:
            created = datetime.fromisoformat(row["created"].replace("Z", "+00:00")).timestamp()
            prior.append((int(created * 1000), reviewed_daily_key(row), row["comment"]))
    before = max(prior)[2] if prior else ""
    meta = {"id": f"{label}-{day}", "author": author.name, "editor": peer.name}
    marker = base64.urlsafe_b64encode(json.dumps(meta).encode()).decode().rstrip("=")
    heading = f'<h3 data-tasktrace-team-merged="{",".join(ids)}">每日进展 · 2026-12-{day}</h3>'
    body = "".join(f"<p>{word}</p>" for word in words.split())
    peer.request("POST", peer.comments, {"comment": f"{heading}{body}<!--tasktrace-team:{marker}-->"},
                 previous=before, status=201)


def check_daily_projection(peers, author, expected, count):
    for peer in peers:
        text = peer.request("GET", f"/tasks/{peer.task_id}/markdown")["markdown"]
        for day, words in expected.items():
            header = f"**2026-12-{day} · {author.name}**"
            check(text.count(header) == 1, f"{peer.name}: missing or duplicate day {day}")
            section = text.split(header)[1].split("**2026-12-")[0].split("## Child")[0]
            actual = re.findall(r"[ABCDE]\d+", section)
            check(actual == words.split(), f"{peer.name}: day {day} expected {words}, got {actual}")
        check(len(peer.rows()) == count, f"{peer.name}: underlying history changed")


def test_staggered_daily_review(server):
    """A reviewer and one offline editor saw a revision that a third editor missed."""
    with clients(server, "bob", "carol", "dave") as peers:
        owner, writer, side, offline = peers
        cases = {
            11: ("A2 B1 C0 D0", "A2 B1 C1 D1"),
            12: ("B1 C0 D0", "B1 C1 D1"),
            13: ("A0 B1 C0 D0", "A0 B1 C1 D1"),
            14: ("A2 B2 C0 D0", "A2 B2 C1 D1"),
        }

        def verify(withdrawn=False):
            expected = {day: value for day, (_, value) in cases.items()}
            expected[15] = "A2 B1 A1 B2" if withdrawn else "A2 B2"
            check_daily_projection(peers, writer, expected, 6 * len(cases) + 5 - int(withdrawn))

        for day in (*cases, 15):
            save_reviewed_revision(writer, writer, day, "base", "A0 B0" if day == 15 else "A0 B0 C0 D0")
        exchange(*peers)
        for day in (*cases, 15):
            save_reviewed_revision(owner, writer, day, "left", "A1 B0" if day == 15 else "A1 B0 C0 D0", ("base",))
        exchange(owner, side)
        for day in (*cases, 15):
            save_reviewed_revision(writer, writer, day, "right", "A0 B1" if day == 15 else "A0 B1 C0 D0", ("base",))
        exchange(owner, writer)
        both = ("left", "right", "base")
        for day, (review, _) in cases.items():
            save_reviewed_revision(owner, writer, day, "review", review, both)
            save_reviewed_revision(side, writer, day, "side", "A1 B0 C1 D0", ("left", "base"))
            save_reviewed_revision(offline, writer, day, "offline", "A0 B0 C0 D1", ("base",))
        save_reviewed_revision(owner, writer, 15, "first", "A2 B1", both)
        save_reviewed_revision(writer, writer, 15, "second", "A1 B2", both)
        exchange(*peers)
        verify()

        # Both editors saw the withdrawn parent. A surviving sibling alone
        # cannot tell us which paragraphs were unchanged in their common base.
        row, = [r for r in owner.rows() if reviewed_daily_key(r) == "right-15"]
        owner.request("DELETE", f'{owner.comments}/{row["id"]}', previous=row["comment"], undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        offline.stop()
        offline.start()
        exchange(*reversed(peers))
        verify(withdrawn=True)
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        verify()


def test_crossed_daily_review(server):
    """Two offline editors each saw only one half of a reviewer's history."""
    with clients(server, "bob", "carol", "dave") as peers:
        left, right, reviewer, offline = peers
        cases = {
            16: ("A2 B2 C0 D0 E0", "A2 B2 C1 D1 E1"),
            17: ("A0 B0 C0 D0 E0", "A0 B0 C1 D1 E1"),
            18: ("C0 D0 E0", "C1 D1 E1"),
            19: ("A2 B2 C0 D0 E0", "A2 A3 B2 B3 C1 D1 E1"),
        }

        expected = {day: value for day, (_, value) in cases.items()}
        for day in cases:
            save_reviewed_revision(right, right, day, "base", "A0 B0 C0 D0 E0")
        exchange(*peers)
        for day in cases:
            save_reviewed_revision(left, right, day, "left", "A1 B0 C0 D0 E0", ("base",))
            save_reviewed_revision(right, right, day, "right", "A0 B1 C0 D0 E0", ("base",))

        # Temporarily hide the first publication from the second editor.
        # Only the reviewer receives both before making the next change.
        left.sync()
        path = left.folder / "actors" / left.name / (left.state["device_id"] + ".json")
        path.rename(path.with_suffix(".offline"))
        try:
            right.sync()
        finally:
            path.with_suffix(".offline").rename(path)
        reviewer.sync()
        check([len(p.rows()) for p in peers] == [n * len(cases) for n in (2, 2, 3, 1)], "wrong initial histories")
        for day, (review, _) in cases.items():
            save_reviewed_revision(reviewer, right, day, "review", review, ("left", "right", "base"))
            save_reviewed_revision(left, right, day, "side-l", "A3 B0 C1 D0 E0" if day == 19 else "A1 B0 C1 D0 E0", ("left", "base"))
            save_reviewed_revision(right, right, day, "side-r", "A0 B3 C0 D1 E0" if day == 19 else "A0 B1 C0 D1 E0", ("right", "base"))
            save_reviewed_revision(offline, right, day, "late", "A0 B0 C0 D0 E1", ("base",))
        exchange(*peers)
        check_daily_projection(peers, right, expected, 7 * len(cases))
        reviewer.stop()
        reviewer.start()
        exchange(*reversed(peers))
        check_daily_projection(peers, right, expected, 7 * len(cases))


def test_partial_review_restart(server):
    """Keep independent choices after a restart and retire only the fields another reviewer resolved."""
    with clients(server, "bob", "carol") as peers:
        owner, member, other = peers
        owner.post(checklist(item("one", "Initial", "Keep")))
        exchange(*peers)
        for writer, status, progress_value in ((owner, "hold", 0.4), (member, "doing", 0.7)):
            change_task(writer, title="Title " + writer.name, description=f"<p>{writer.name}</p>",
                        status=status, percent_done=progress_value)
            writer.replace_list("Initial", "Entry " + writer.name)
        owner.sync()
        decisions = {}
        for reader in (member, other, owner):
            result = reader.sync(conflicts=5)
            decisions[reader] = {entry["field"]: entry for entry in result["conflicts"]}
        pending = set(decisions[owner])
        for reviewer, field, selected in (
            (owner, "title", "Title bob"),
            (member, "description", "<p>alice</p>"),
            (other, "status", "doing"),
            (owner, "percent_done", "0.4"),
            (member, "outstanding:one", "Entry bob"),
        ):
            reviewer.stop()
            reviewer.start()
            row = decisions[reviewer][field]
            value, = [opt["value"] for opt in row["options"] if selected in opt["value"]]
            decision = dict(share_id=row["share_id"], resolutions=[dict(conflict_id=row["id"], value=value)])
            result = reviewer.request("POST", RESOLVE, decision, status=201)
            pending.remove(field)
            for source in (result, result["bindings"][0], reviewer.state["bindings"][0]):
                current = {entry["field"] for entry in source.get("conflicts", [])}
                check(current == pending, f"{reviewer.name}: expected {pending} after {field}, got {current}")
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="Title bob", description="<p>alice</p>", status="doing", percent_done=0.4)
                text = peer.current_list()["comment"]
                check(text.count("Entry bob") == text.count("Keep") == 1, "shared item lost or duplicated")


def test_task_changes_before_receiving_resolution(server):
    """Editing the selected version back to the original value is still an intentional edit."""
    for resolve_another in (False, True):
        with clients(server, "bob") as peers:
            owner, member = peers
            change_task(owner, title="Owner", status="hold", percent_done=0.4, description="First")
            change_task(member, title="Member", status="doing", percent_done=0.8, description="Second")
            owner.sync()
            pending = member.sync(conflicts=4)["conflicts"]
            conflicts = owner.sync(conflicts=4)["conflicts"]
            choices = []
            for conflict in conflicts:
                if resolve_another and conflict["field"] == "description":
                    continue
                selected, = [opt["value"] for opt in conflict["options"] if opt["author"] == member.name]
                choices.append(dict(conflict_id=conflict["id"], value=selected))
            owner.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            change_task(member, title="Shared", status="to-do", percent_done=0)
            if resolve_another:
                row, = [c for c in pending if c["field"] == "description"]
                choice = dict(conflict_id=row["id"], value="Second")
                member.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=[choice]), status=201)
            member.stop()
            member.start()
            owner.sync()
            member.sync()
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="Shared", status="to-do", percent_done=0, description="Second")


def test_notice_batch(server):
    """Every saved entry in one offline batch has its own stable, local target."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        for peer in (owner, writer):
            peer.post(progress(peer.name, "First report"))
            peer.post(progress(peer.name, "Second report").replace("2026-12-10", "2026-12-11"))
            peer.request("POST", f"/tasks/{node_id(peer, 'child')}/comments",
                         {"comment": progress(peer.name, "Child report")})
        owner.post(checklist(item("a", "One"), item("b", "Two")))
        exchange(*peers)
        reader_ids = set()
        for peer, expected in ((owner, 3), (writer, 5), (reader, 8)):
            notices = peer.sync()["notifications"]
            ids = {notice["id"] for notice in notices}
            if peer is reader:
                reader_ids = ids
            check(len(ids) == len(notices) == expected, f"{peer.name}: missing or duplicate batch notifications")
            check(sum(n["node_id"] == "child" for n in notices) == (2 if peer is reader else 1),
                  "parent notification masked a child update")
            targets = set()
            for notice in notices:
                task = node_id(peer, notice["node_id"])
                check(notice["actor"] != peer.name and notice.get("task_id") == task, "incorrect task or sender")
                comment = notice.get("comment_id")
                check(comment, "unresolved activity")
                rows = peer.request("GET", f"/tasks/{task}/comments?per_page=100")["items"]
                row, = [row for row in rows if row["id"] == comment]
                if notice.get("outstanding_id"):
                    check('data-item-id="' + notice["outstanding_id"] + '"' in row["comment"], "wrong item")
                else:
                    check("report" in row["comment"], "incorrect report")
                targets.add((task, comment))
            check(len(targets) == expected, "multiple notices point to the same saved entry")
            peer.stop()
            peer.start()
            current = peer.sync()["notifications"]
            check(len(current) == expected and {n["id"] for n in current} == ids, "batch changed on restart")

        # A revision on another member's progress belongs to the editor.
        owner.post(progress(writer.name, "Edited report", owner.name))
        exchange(*peers)
        fresh, = [n for n in reader.sync()["notifications"] if n["id"] not in reader_ids]
        check(fresh["actor"] == owner.name and fresh["comment_id"], "correction lost editor or target")


def test_notice_retry(server):
    """Failure to write one inbox never replays notifications to the others."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        blocked = owner.folder / "notifications" / reader.name
        blocked.parent.mkdir(exist_ok=True)
        blocked.write_text("simulate temporary inbox outage", encoding="utf8")
        owner.post(progress(owner.name, "Pending"))
        owner.request("POST", f"/tasks/{node_id(owner, 'child')}/comments", {"comment": "<p>Private</p>"})
        owner.sync()
        sent = writer.sync()["notifications"]
        check(len(sent) == 2, "working inbox missed updates")
        writer.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})
        owner.stop()
        blocked.unlink()
        change_access(owner, reader, "child", False, readable=False)
        owner.start()
        exchange(*peers)
        pending, = reader.sync()["notifications"]
        check(pending["node_id"] == "root" and pending.get("comment_id"), "retry did not check live access")
        check(not list((owner.folder / "notifications" / writer.name).glob("*.json")), "successful inbox retried")
        change_access(owner, reader, "child", True)
        exchange(*peers)
        check([n["id"] for n in reader.sync()["notifications"]] == [pending["id"]], "stale retry survived revocation")


def test_notice_during_resolution(server):
    """Resolving a conflict also publishes comments saved since the conflict opened."""
    with clients(server, "bob") as (owner, writer):
        conflict = competing_titles(owner, writer)
        writer.post(progress(writer.name, "Report during review"))
        resolve_choice(writer, conflict, "Second title")
        exchange(owner, writer)
        notice, = owner.sync()["notifications"]
        check(notice["actor"] == writer.name and notice.get("comment_id"), "resolution swallowed a report")
        writer.request("PUT", "/tasktrace/team/configure", {"share_id": owner.share, "notify": False})
        writer.post(progress(writer.name, "Silent update"))
        exchange(owner, writer)
        writer.request("PUT", "/tasktrace/team/configure", {"share_id": owner.share, "notify": True})
        writer.post("<p>Next update</p>")
        exchange(owner, writer)
        others = [n for n in owner.sync()["notifications"] if n["id"] != notice["id"]]
        check(len(others) == 1 and others[0].get("comment_id"), "turning on notices replayed muted reports")


def test_reorder_and_undo_move(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, other = peers
        owner.post(checklist(item("entry", "Test"), item("b", "Middle"), item("c", "Last")))
        exchange(*peers)
        transfer(writer, writer.task_id, writer.task_id)
        other.replace_list("Middle", "Changed elsewhere")
        other.sync()
        exchange(*peers)
        for peer in peers:
            markup = peer.current_list()["comment"]
            check(re.findall(r'data-id="([^"]+)"', markup) == ["b", "c", "entry"], "order reverted")
            check("Changed elsewhere" in markup, "edit during reorder lost")
        transfer(writer, writer.task_id, node_id(writer, "child"), undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            check(len(task_entries(peer, peer.task_id)) == 1, "undo lost original")
            check(not task_entries(peer, node_id(peer, "child")), "undo left duplicate")
            check(sum('data-item-id="entry"' in row for row in peer.history()) == 1, "undo leaked activity")


def test_moved_item_conflict(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        owner.post(checklist(item("entry", "Original", "Base note")))
        exchange(*peers)
        owner.replace_list("Base note", "Owner edit")
        transfer(owner, owner.task_id, node_id(owner, "child"))
        writer.replace_list("Base note", "Member edit")
        owner.sync()
        for peer in (writer, reader, owner, writer):
            conflict, = peer.sync(conflicts=1)["conflicts"]
            check(conflict["field"] == "outstanding:entry" and conflict["node_id"] == "child",
                  "review pointed to the old parent")
            check(not task_entries(peer, peer.task_id), "conflicting move left a duplicate")
            check(len(conflict["options"]) == 2 and all(o["value"] for o in conflict["options"]),
                  "expected two real edits")
        value, = [o["value"] for o in conflict["options"] if "Member edit" in o["value"]]
        writer.request("POST", RESOLVE, dict(
            share_id=owner.share, resolutions=[dict(conflict_id=conflict["id"], value=value)]
        ))
        exchange(*peers)
        for peer in peers:
            entry, = task_entries(peer, node_id(peer, "child"))
            check("Member edit" in entry and not task_entries(peer, peer.task_id), "choice lost")


def test_move_image_round_trip(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, _ = peers
        png = pixel((99, 46, 10))
        src = re.search(r'src="([^"]+)"', owner.upload(png))[1]
        title = 'First<img data-src="' + src.replace('/v1/', '/v2/') + '" src="#">'
        note = 'Note<img data-tasktrace-src="' + src + '" src="blob:preview">'
        owner.post(checklist(item("entry", title, note), item("other", "Independent")))
        exchange(*peers)
        for source, target in [("root", "child"), ("child", "root")] * 2:
            transfer(writer, node_id(writer, source), node_id(writer, target))
            exchange(*peers)
            for peer in peers:
                task = node_id(peer, target)
                entry, = task_entries(peer, task)
                paths = re.findall(r"/api/v[12](/tasks/\d+/attachments/\d+)", entry)
                check(len(paths) == 2 and paths[0] == paths[1] and paths[0].startswith(f"/tasks/{task}/"),
                      f"{peer.name}: bad image references")
                check(peer.request("GET", paths[0]) == png, f"{peer.name}: PNG mismatch")
                for node in ("root", "child"):
                    files = peer.request("GET", f"/tasks/{node_id(peer, node)}").get("attachments") or []
                    check(len(files) == 1, f"{peer.name}: {node} has {len(files)} copies")


def test_missing_actor_copy(server):
    """Losing a reader's published copy must not create permanent pending edits."""
    with clients(server, "readonly") as (owner, reader):
        png = pixel((16, 42, 77))
        owner.post(checklist(item("entry", "Initial", "Body " + owner.upload(png))))
        exchange(owner, reader)
        reader.sync()
        path = owner.folder / "actors" / reader.name / (reader.state["device_id"] + ".json")
        path.rename(path.with_suffix(".offline"))
        reader.stop()
        reader.start()
        owner.replace_list("Initial", "Next")
        owner.sync()
        reader.sync()
        reader.sync()
        check(path.exists() and "Next" in reader.current_list()["comment"], "reader stuck")
        reader.check_image(reader.current_list()["comment"], png)


def test_attachment_permission_changes(server):
    """Read-only users may sync existing files, not publish arbitrary attachments."""
    with clients(server, "bob", "readonly") as peers:
        owner, writer, reader = peers
        owner.post(checklist(item("x", "Entry", "Original"), item("y", "Keep")))
        public, unsent, allowed = (pixel(row) for row in [(1, 2, 3), (3, 4, 5), (6, 7, 8)])
        owner.upload(public)
        exchange(*peers)
        reader.sync()

        def unavailable(image):
            digest = hashlib.sha256(image).hexdigest()
            check(not (owner.folder / "attachments" / digest).exists(), "unauthorized image was uploaded")
            for file in (owner.folder / "actors").glob("*/*.json"):
                check(digest not in file.read_text(encoding="utf-8"), "withheld image in published snapshot")

        def expect_denied(peer):
            try:
                peer.upload(unsent)
            except AssertionError as error:
                check("HTTP 403" in str(error), f"unexpected upload failure: {error}")
                return
            raise AssertionError("a read-only member could upload an arbitrary attachment")

        def files(peer):
            return peer.request("GET", f"/tasks/{peer.task_id}").get("attachments") or []

        expect_denied(reader)
        check(len(files(reader)) == 1, "a reader lost access to an existing attachment")
        writer.upload(unsent)
        for target in ("root", "root/outstanding/x", "root/outstanding/y"):
            change_access(owner, writer, target, False)
        writer.sync(pending=True)
        writer.stop()
        writer.start()
        writer.sync(pending=True)
        expect_denied(writer)
        owner.sync()
        reader.sync()
        unavailable(unsent)
        check(len(files(owner)) == len(files(reader)) == 1, "a standalone file was published")
        check(len(files(writer)) == 2, "local copy of an unsent file is missing")

        # An explicit item grant authorizes the referenced photo only.
        change_access(owner, writer, "root/outstanding/x", True)
        writer.replace_list("Original", "Updated " + writer.upload(allowed))
        writer.sync(pending=True)
        owner.sync()
        reader.sync()
        for peer in (owner, reader):
            peer.check_image(peer.current_list()["comment"], allowed)
            check(len(files(peer)) == 2, "wrong files published with a writable item")
        unavailable(unsent)
        change_access(owner, writer, "root", True)
        exchange(*peers)
        for peer in peers:
            check(len(files(peer)) == 3, "a file was lost or duplicated on permission restore")
            peer.check_image(peer.current_list()["comment"], allowed)


def test_move_to_new_child(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, _ = peers
        owner.post(checklist(item("entry", "Move to new child", "Before")))
        exchange(*peers)
        target = owner.task("New child", owner.task_id)
        transfer(owner, owner.task_id, target)
        owner.sync()
        writer.replace_list("Before", "Saved while offline")
        writer.sync()
        exchange(*peers)
        for peer in peers:
            dest, = set(peer.state["bindings"][0]["node_tasks"]) - {"root", "child"}
            entry, = task_entries(peer, node_id(peer, dest))
            check("Saved while offline" in entry, "late edit lost when a child was created")
            check(not task_entries(peer, peer.task_id), "new child duplicated the item")


def test_destination_restricted_after_edit(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, reader = peers
        owner.post(checklist(item("entry", "Move", "Before")))
        exchange(*peers)
        writer.replace_list("Before", "Pending note")
        change_access(owner, writer, "child", False)
        transfer(owner, owner.task_id, node_id(owner, "child"))
        owner.sync()
        writer.sync(pending=True)
        owner.sync()
        reader.sync()
        for peer in (owner, reader):
            entry, = task_entries(peer, node_id(peer, "child"))
            check("Before" in entry, "published without permission")
            check(not task_entries(peer, peer.task_id), "unauthorized edit created a duplicate")
        writer.stop()
        writer.start()
        writer.sync(pending=True)
        check("Pending note" in writer.current_list()["comment"], "offline local edit lost")
        change_access(owner, writer, "child", True)
        change_access(owner, writer, "child/outstanding/entry", True)
        writer.sync()
        exchange(*peers)
        for peer in peers:
            entry, = task_entries(peer, node_id(peer, "child"))
            check("Pending note" in entry, "not merged after grant")
            check(not task_entries(peer, peer.task_id), "duplicate after grant")


def test_cold_attachment_audit(server):
    """Spread a cold scan across syncs without holding back unrelated work."""
    with clients(server, "bob", "carol") as peers:
        owner, member, reader = peers
        originals = [pixel((152, 30 + i, 94)) for i in range(23)]
        for picture in originals:
            owner.upload(picture)
        owner.post(checklist(item("cold", "Original")))
        exchange(*peers)
        for peer in peers:
            peer.stop()
        shared = owner.folder / "attachments"
        files = [shared / hashlib.sha256(data).hexdigest() for data in originals]
        for path, data in zip(files, originals):
            path.write_bytes(data[:-1] + bytes([data[-1] ^ 1]))
        for peer in peers:
            peer.start()
        owner.replace_list("Original", "Independent title")
        member.post(progress(member.name, "Bob adds a report"))
        reader.post(progress(reader.name, "Carol adds a report"))
        owner.sync()
        repaired = sum(path.read_bytes() == data for path, data in zip(files, originals))
        check(0 < repaired < len(originals), "expected a limited first pass")
        exchange(*peers)
        for peer in peers:
            check("Independent title" in peer.current_list()["comment"], "missing edited item")
            check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == len(originals),
                  "wrong image count after repair")
            for author in ("Bob", "Carol"):
                check(sum(author + " adds a report" in row for row in peer.history()) == 1,
                      f"{peer.name}: lost or duplicated {author}'s report")
        check(all(path.read_bytes() == data for path, data in zip(files, originals)), "incomplete repair")


def test_corrupt_shared_attachment(server):
    """A healthy publisher must repair a damaged file before another import can succeed."""
    png = pixel((44, 33, 97))
    with clients(server, "bob", "carol", "david") as peers:
        owner, member, first, second = peers
        owner.post(checklist(item("one", "Task image", "Caption " + owner.upload(png))))
        owner.sync()
        member.sync()
        shared = owner.folder / "attachments" / hashlib.sha256(png).hexdigest()
        for damaged, publisher, late in ((png[:8], owner, first), (bytes([png[0] ^ 1]) + png[1:], member, second)):
            shared.write_bytes(damaged)
            late.post(progress(late.name, "Work before import " + late.name))
            result = late.request("POST", SYNC)
            check("integrity check" in result["bindings"][0].get("last_error", ""), "imported a corrupt image")
            publisher.sync()
            check(shared.read_bytes() == png, "verified publisher did not repair the shared original")
            late.sync()
            late.check_image(late.current_list()["comment"], png)
        exchange(*peers)
        for peer in peers:
            peer.check_image(peer.current_list()["comment"], png)
            for author in (first, second):
                check(sum("Work before import " + author.name in c for c in peer.history()) == 1,
                      f"{peer.name}: lost or duplicated a concurrent report")
            check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == 1,
                  f"{peer.name}: imported the picture more than once")


def test_corrupt_local_attachment(server):
    """Never turn a damaged local blob under an existing ID into an uploaded replacement."""
    png = pixel((77, 88, 99))
    with clients(server, "bob", "carol") as peers:
        owner, member, later = peers
        owner.post(checklist(item("one", "Task image", "Caption " + owner.upload(png))))
        owner.sync()
        member.sync()
        original = member.check_image(member.current_list()["comment"], png)
        local, = [p for p in (member.data / "files").iterdir()
                  if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
        folder = owner.folder / "attachments"
        shared = folder / hashlib.sha256(png).hexdigest()
        member.post(progress(member.name, "Independent pending report"))
        owner.replace_list("Task image", "Updated title")
        for bad in (png[:8], bytes([png[0] ^ 1]) + png[1:]):
            local.write_bytes(bad)
            if len(bad) == len(png):
                shared.write_bytes(png[:-1] + bytes([png[-1] ^ 1]))
                result = member.request("POST", SYNC)
                check(result["bindings"][0].get("last_error") and local.read_bytes() == bad,
                      "overwrote a local file using an unverified shared copy")
                member.stop()
                owner.sync()
                member.start()
            member.sync()
            check(local.read_bytes() == png and shared.read_bytes() == png, "missing repaired image")
            check(not (folder / hashlib.sha256(bad).hexdigest()).exists(), "published a damaged local attachment")
            check(member.check_image(member.current_list()["comment"], png) == original, "local ID changed")
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            check("Updated title" in html, f"{peer.name}: missed owner's concurrent change")
            peer.check_image(html, png)
            check(sum("Independent pending report" in c for c in peer.history()) == 1, "lost or duplicated report")
            check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == 1,
                  f"{peer.name}: duplicated repaired image")


def test_missing_actor_and_local_image(server):
    """Use the last committed local snapshot if both the actor file and a downloaded image disappear."""
    png = pixel((31, 94, 172))
    with clients(server, "bob") as (owner, member):
        owner.post(checklist(item("entry", "Initial", "Photo " + owner.upload(png))))
        owner.sync()
        member.sync()
        member.sync()  # Persist a matching previous publication in the recovery journal.
        original = member.check_image(member.current_list()["comment"], png)
        actor = owner.folder / "actors" / member.name / (member.state["device_id"] + ".json")
        journal = read_json(next((member.data / "team-sync-recovery").glob("*.json")))
        check(journal["published_hash"] == member.state["bindings"][0]["last_snapshot_hash"] and
              journal["previous"]["tasks"] == read_json(actor)["tasks"], "missing recovery baseline")
        local, = [p for p in (member.data / "files").iterdir()
                  if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
        member.stop()
        actor.rename(actor.with_suffix(".offline"))
        local.rename(local.with_suffix(".offline"))
        owner.replace_list("Initial", "Updated while offline")
        owner.sync()
        check((owner.folder / "attachments" / hashlib.sha256(png).hexdigest()).read_bytes() == png,
              "shared recovery source missing")
        member.start()
        member.post(progress(member.name, "Report after restart"))
        member.sync()
        check(actor.is_file() and local.read_bytes() == png, "missing recovered publication or image")
        check(member.check_image(member.current_list()["comment"], png) == original, "attachment ID changed")
        member.stop()
        member.start()
        exchange(owner, member)
        for peer in (owner, member):
            html = peer.current_list()["comment"]
            check("Updated while offline" in html, f"{peer.name}: missed the owner's edit")
            peer.check_image(html, png)
            check(sum("Report after restart" in row for row in peer.history()) == 1,
                  f"{peer.name}: missing or duplicate report")
            check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == 1,
                  f"{peer.name}: duplicate attachment")


def test_missing_task_and_moved_blob(server):
    """No access while revoked, including after a move. Repair when the owner grants access again."""
    png = pixel((5, 25, 66))
    for moved in (False, True):
        with clients(server, "bob") as (owner, member):
            owner.post(checklist(item("entry", "Entry", "Note " + owner.upload(png))))
            exchange(owner, member)
            original = member.check_image(member.current_list()["comment"], png)
            local, = [p for p in (member.data / "files").iterdir()
                      if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
            scope = "root/outstanding/entry" if moved else "root"
            if not moved:
                local.rename(local.with_suffix(".offline"))
            change_access(owner, member, scope, False, readable=False)

            def sync_hidden():
                result = member.request("POST", SYNC)
                check(not result["conflicts"] and not any(b.get("last_error") for b in result["bindings"]),
                      "revocation blocked by missing image")
                check(not local.exists(), "downloaded a revoked file")

            if moved:
                member.sync()
                local.rename(local.with_suffix(".offline"))
            else:
                sync_hidden()
            member.stop()
            if moved:
                transfer(owner, owner.task_id, node_id(owner, "child"))
                owner.sync()
            member.start()
            sync_hidden()
            if moved:
                change_access(owner, member, "child/outstanding/entry", True)
            change_access(owner, member, scope, True)
            member.sync()
            member.sync()
            if moved:
                member.task_id = node_id(member, "child")
            restored = member.check_image(member.current_list()["comment"], png)
            check(moved or restored == original, "unnecessarily replaced local image ID")
            check(len(member.request("GET", f"/tasks/{member.task_id}")["attachments"]) == 1,
                  "duplicate image on re-grant")


def test_conflict_with_damaged_duplicate(server):
    png = pixel((19, 132, 178))
    for missing_actor in (False, True):
        with clients(server, "bob") as (owner, member):
            member.upload(png)
            member.post(checklist(item("entry", "Entry", "Note " + member.upload(png))))
            exchange(owner, member)
            original = member.check_image(member.current_list()["comment"], png)
            attachments = member.request("GET", f"/tasks/{member.task_id}")["attachments"]
            other, = [a for a in attachments if str(a["id"]) != original.split("/")[-1]]
            local = member.data / "files" / str(other["file"]["id"])
            conflict = competing_titles(owner, member)
            if missing_actor:
                actor = owner.folder / "actors" / member.name / (member.state["device_id"] + ".json")
                actor.rename(actor.with_suffix(".offline"))
            bad = bytes([png[0] ^ 1]) + png[1:]
            local.write_bytes(bad)
            if missing_actor:
                choice = dict(conflict_id=conflict["id"], value="First title")
                body = dict(share_id=conflict["share_id"], resolutions=[choice])
                member.request("POST", RESOLVE, body, status=409)
                check(not (owner.folder / "attachments" / hashlib.sha256(bad).hexdigest()).exists(),
                      "stale review published a corrupt image")
                conflict = expect_title_conflict(member, "First title", "Second title")
            resolve_choice(member, conflict, "First title")
            check(not (owner.folder / "attachments" / hashlib.sha256(bad).hexdigest()).exists(),
                  f"published corrupted duplicate when resolving, missing actor {missing_actor}")
            check(local.read_bytes() == png, "missing duplicate recovery")
            exchange(owner, member)
            for peer in (owner, member):
                check_task(peer, title="First title")
                peer.check_image(peer.current_list()["comment"], png)


def test_duplicate_local_blob_recovery(server):
    png = pixel((5, 117, 66))
    with clients(server, "bob") as (owner, member):
        member.upload(png)
        member.post(checklist(item("entry", "Entry", "Note " + member.upload(png))))
        exchange(owner, member)
        original = member.check_image(member.current_list()["comment"], png)
        attachments = member.request("GET", f"/tasks/{member.task_id}")["attachments"]
        check(len(attachments) == 2, "test needs two source IDs for the same image")
        other, = [a for a in attachments if str(a["id"]) != original.split("/")[-1]]
        local = member.data / "files" / str(other["file"]["id"])
        check(local.read_bytes() == png, "wrong duplicate file")
        member.stop()
        local.rename(local.with_suffix(".offline"))
        member.start()
        member.post(progress(member.name, "Pending report with duplicate images"))
        exchange(member, owner)
        check(local.read_bytes() == png, "could not recover the secondary source")
        local.write_bytes(bytes([png[0] ^ 1]) + png[1:])
        exchange(owner, member)
        check(local.read_bytes() == png, "could not repair the secondary source")
        check(member.check_image(member.current_list()["comment"], png) == original, "primary ID changed")
        owner.check_image(owner.current_list()["comment"], png)
        check(len(owner.request("GET", f"/tasks/{owner.task_id}")["attachments"]) == 1, "duplicate imported image")
        check(sum("Pending report with duplicate images" in c for c in owner.history()) == 1,
              "lost or duplicated progress when repairing a secondary image")


def test_revoked_shared_repair(server):
    """An item hidden by the owner must not use a revoked member as the repair source."""
    png = pixel((5, 12, 66))
    with clients(server, "bob") as (owner, member):
        owner.post(checklist(item("entry", "Entry", "Note " + owner.upload(png))))
        exchange(owner, member)
        shared = owner.folder / "attachments" / hashlib.sha256(png).hexdigest()
        change_access(owner, member, "root/outstanding/entry", False, readable=False)
        shared.write_bytes(png[:4])
        member.sync()
        member.sync()
        check(shared.read_bytes() == png[:4], "revoked user republished the hidden image")
        check(not any("Entry" in row for row in member.history()), "revoked note still visible")
        owner.sync()
        check(shared.read_bytes() == png, "owner did not restore the original")
        change_access(owner, member, "root/outstanding/entry", True)
        exchange(owner, member)
        member.check_image(member.current_list()["comment"], png)


def test_moved_image_partial_grant(server):
    """Access to the old location alone must not reveal a moved image or stall other updates."""
    png = pixel((5, 35, 166))
    for missing in (False, True):
        with clients(server, "bob") as (owner, member):
            owner.post(checklist(item("entry", "Entry", "Note " + owner.upload(png))))
            exchange(owner, member)
            member.check_image(member.current_list()["comment"], png)
            change_access(owner, member, "root/outstanding/entry", False, readable=False)
            member.sync()
            local, = [p for p in (member.data / "files").iterdir()
                      if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
            if missing:
                local.rename(local.with_suffix(".offline"))
            transfer(owner, owner.task_id, node_id(owner, "child"))
            owner.sync()
            member.sync()
            change_access(owner, member, "root/outstanding/entry", True)
            owner.post(progress(owner.name, "Visible independent update"))
            owner.sync()
            for _ in range(2):
                member.stop()
                member.start()
                member.sync()
                check(sum("Visible independent update" in c for c in member.history()) == 1,
                      "old private file blocked unrelated progress")
                for node in ("root", "child"):
                    task = node_id(member, node)
                    check(not member.request("GET", f"/tasks/{task}").get("attachments"),
                          f"private image reappeared under {node}")
                check(not missing or not local.exists(), "recovered an image still private at destination")
            change_access(owner, member, "root/outstanding/entry", False, readable=False)
            change_access(owner, member, "child/outstanding/entry", True)
            member.post(progress(member.name, "Independent reply"))
            exchange(owner, member)
            check(sum("Independent reply" in c for c in owner.history()) == 1, "lost member progress")
            check(not member.request("GET", f"/tasks/{member.task_id}").get("attachments"),
                  "restored old attachment without read access")
            member.task_id = node_id(member, "child")
            member.check_image(member.current_list()["comment"], png)


def test_undo_while_deletion_is_pending(server):
    """Withdrawing the only deletion should let the two surviving edits merge."""
    for mode in ("identical", "independent", "plain"):
        with clients(server, "bob") as (owner, writer):
            owner.post(checklist(item("one", "SameLabel", "OldMemo"), item("keep", "Neighbor")))
            exchange(owner, writer)
            original = 'data-id="one" data-progress="0"'
            updated = 'data-id="one" data-progress="40"'
            if mode == "identical":
                owner.replace_list(original, updated)
            elif mode == "independent":
                owner.replace_list("OldMemo", "EditedMemo")
            writer.replace_list(original, updated)
            remove_item(owner, "one", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            owner.sync()
            writer.sync(conflicts=1)
            owner.request("POST", "/tasktrace/undo", {"id": step})
            if mode == "independent":
                owner.replace_list("</ul>", item("new", "SameLabel", "NewMemo") + "</ul>")
                owner.stop()
                owner.start()
            owner.sync()
            exchange(owner, writer)
            history = {}
            for peer in (owner, writer):
                body = peer.current_list()["comment"]
                check(updated in body and body.count('data-id="one"') == 1 and body.count("Neighbor") == 1,
                      f"{mode} {peer.name}: stale deletion or lost pending edit")
                if mode == "independent":
                    check("EditedMemo" in body and body.count("SameLabel") == 2 and
                          body.count('data-id="new"') == 1 and body.count("NewMemo") == 1,
                          f"{peer.name}: mixed up the restored and the new entry")
                notices = peer.sync()["notifications"]
                targets = {notice["comment_id"] for notice in notices}
                check(len(targets) == len(notices), "duplicate notifications")
                history[peer.name] = sorted(r["id"] for r in peer.rows())
                peer.request("POST", "/tasktrace/team/notifications/delete", {"ids": []})
                peer.stop()
                peer.start()
            exchange(owner, writer)
            for peer in (owner, writer):
                check(not peer.sync()["notifications"], f"{peer.name}: replayed notices")
                check(sorted(r["id"] for r in peer.rows()) == history[peer.name], "replayed comments")


def test_undo_item_preserves_competing_edits(server):
    """An independent deletion still matters. Reject only the withdrawn choice."""
    for operation in ("note", "delete", "passive"):
        members = ("bob",) if operation == "note" else ("bob", "carol")
        with clients(server, *members) as peers:
            owner, writer = peers[:2]
            owner.post(checklist(item("one", "SameLabel", "OldMemo"), item("keep", "Neighbor")))
            exchange(*peers)
            owner.replace_list("OldMemo", "AliceMemo")
            writer.replace_list("OldMemo", "BobMemo")
            remove_item(owner, "one", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            if operation == "delete":
                remove_item(peers[2], "one")
            owner.sync()
            if operation == "passive":
                peers[2].sync()
            writer.sync(conflicts=1)
            if operation == "delete":
                peers[2].sync(conflicts=1)
            owner.request("POST", "/tasktrace/undo", {"id": step})
            for peer in peers:
                conflict, = peer.sync(conflicts=1)["conflicts"]
                choices = [option["value"] for option in conflict["options"]]
                check(("" in choices) == (operation == "delete") and
                      sum("AliceMemo" in value for value in choices) == 1 and
                      sum("BobMemo" in value for value in choices) == 1,
                      f"{peer.name} {operation}: wrong review options {choices}")
            choice = "" if operation == "delete" else next(v for v in choices if "BobMemo" in v)
            resolve_choice(peer, conflict, choice)
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check("AliceMemo" not in html and ("BobMemo" in html) == (operation != "delete"),
                      "the saved choice did not survive another sync")


def test_missing_local_file_metadata(server):
    """Only the verified shared image may restore a missing local file row."""
    png = pixel((89, 66, 39))
    for missing in (False, True):
        with clients(server, "bob", "carol") as peers:
            owner, member, _ = peers
            owner.post(checklist(item("x", "Headline", "Note " + owner.upload(png))))
            owner.sync()
            member.sync()
            original = member.check_image(member.current_list()["comment"], png)
            file_id = member.request("GET", f"/tasks/{member.task_id}")["attachments"][0]["file"]["id"]
            local = member.data / "files" / str(file_id)
            member.stop()
            if missing:
                local.rename(local.with_suffix(".offline"))
            with closing(sqlite3.connect(member.database)) as conn:
                check(conn.execute("DELETE FROM files WHERE id=?", (file_id,)).rowcount == 1,
                      "test requires file metadata")
                conn.commit()
            owner.replace_list("Headline", "Updated headline")
            owner.sync()
            member.start()
            member.post(progress(member.name, "Pending unrelated work"))
            member.sync()
            member.stop()
            member.start()
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check("Updated headline" in html and sum("Pending unrelated work" in c for c in peer.history()) == 1,
                      f"{peer.name}: lost or duplicated an edit")
                path = peer.check_image(html, png)
                check(peer is not member or path == original, "attachment ID changed")
                check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == 1,
                      f"{peer.name}: duplicated attachment")


def test_deleted_private_move_image(server):
    """Reopening the old location must not re-expose the image of a deleted private item."""
    png = pixel((31, 79, 161))
    for missing in (True, False):
        with clients(server, "bob") as (owner, member):
            tag = owner.upload(png)
            owner.post(checklist(item("entry", "Entry", "Note " + tag)))
            child = node_id(owner, "child")
            owner.request("POST", f"/tasks/{child}/comments", {"comment": checklist(item("other", "Unrelated"))})
            exchange(owner, member)
            member.check_image(member.current_list()["comment"], png)
            local, = [p for p in (member.data / "files").iterdir()
                      if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
            change_access(owner, member, "root/outstanding/entry", False, readable=False)
            member.sync()
            if missing:
                local.rename(local.with_suffix(".offline"))
            member.stop()
            transfer(owner, owner.task_id, child)
            owner.sync()
            member.start()
            member.sync()
            owner.task_id = child
            entry, = task_entries(owner, child)
            child_path = owner.check_image(entry, png)
            remove_item(owner, "entry")
            if not missing:
                owner.request("DELETE", child_path)
            owner.sync()
            owner.task_id = node_id(owner, "root")
            if not missing:
                owner.request("DELETE", owner.check_image(tag, png))
                owner.sync()
            member.sync()
            check(not member.request("GET", f"/tasks/{member.task_id}").get("attachments"),
                  "revived private image after deletion")
            change_access(owner, member, "root/outstanding/entry", True)
            owner.post(progress(owner.name, "Independent edit"))
            owner.sync()
            member.sync()
            member.stop()
            member.start()
            member.sync()
            check(any("Independent edit" in c for c in member.history()), "blocked an independent update")
            for node in ("root", "child"):
                task = node_id(member, node)
                check(not member.request("GET", f"/tasks/{task}").get("attachments"),
                      f"deleted private image reappeared under {node}")
            check(not missing or not local.exists(), "downloaded private image after deletion")


def test_missing_local_attachment_blob(server):
    """A lost local blob with a live DB row must not block unrelated progress."""
    png = pixel((42, 64, 135))
    with clients(server, "bob") as peers:
        owner, member = peers
        image = owner.upload(png)
        owner.post(checklist(item("one", "Headline", "Shared image " + image)))
        exchange(*peers)
        original = member.check_image(member.current_list()["comment"], png)
        local, = [p for p in (member.data / "files").iterdir()
                  if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
        local.rename(local.with_suffix(".offline"))
        shared = owner.folder / "attachments" / hashlib.sha256(png).hexdigest()
        check(shared.read_bytes() == png, "expected a shared recovery source")
        member.post(progress(member.name, "Report after losing a local image"))
        # Corrupt the synthetic shared copy without changing its length.
        shared.write_bytes(bytes([png[0] ^ 1]) + png[1:])
        result = member.request("POST", SYNC)
        check(result["bindings"][0].get("last_error") and not local.exists(), "accepted a damaged file")
        shared.write_bytes(png)
        member.sync()
        member.stop()
        member.start()
        exchange(*peers)
        check(local.read_bytes() == png, "did not repair the original file")
        check(member.check_image(member.current_list()["comment"], png) == original, "attachment ID changed")
        for peer in peers:
            check(sum("Report after losing a local image" in row for row in peer.history()) == 1,
                  f"{peer.name}: lost or duplicated the pending progress")
            check(len(peer.request("GET", f"/tasks/{peer.task_id}")["attachments"]) == 1,
                  f"{peer.name}: created a duplicate attachment")


def test_missing_revoked_blob(server):
    png = pixel((22, 41, 13))
    with clients(server, "bob") as peers:
        owner, member = peers
        image = owner.upload(png)
        owner.post(checklist(item("one", "Headline", "Shared image " + image)))
        exchange(*peers)
        original = member.check_image(member.current_list()["comment"], png)
        local, = [p for p in (member.data / "files").iterdir()
                  if p.name.isdigit() and p.is_file() and p.read_bytes() == png]
        local.rename(local.with_suffix(".offline"))
        change_access(owner, member, "root/outstanding/one", False, readable=False)
        member.sync()
        check(not local.exists(), "recovered a revoked image")
        check(not any("Headline" in c for c in member.history()), "revoked text still visible")
        change_access(owner, member, "root/outstanding/one", True, readable=True)
        member.sync()
        check(member.check_image(member.current_list()["comment"], png) == original, "expected re-granted image")


def test_item_access(server):
    with clients(server, "bob") as (owner, member):
        owner.post(checklist(item("x", "item-x"), item("y", "item-y")))
        owner.sync()
        member.sync()
        change_access(owner, member, "root/outstanding/x", False)
        member.replace_list("item-x", "forbidden", status=403)
        member.replace_list("item-y", "allowed")
        member.sync()
        owner.sync()
        check("allowed" in owner.current_list()["comment"], "sibling write did not sync")

        # Lower the task's permission without changing y's explicit write grant.
        change_access(owner, member, "root", False)
        member.replace_list("allowed", "explicit-grant")
        member.replace_list("item-x", "forbidden", status=403)
        member.replace_list("</ul>", item("new", "forbidden") + "</ul>", status=403)
        member.sync()
        owner.sync()
        for peer in (owner, member):
            html = peer.current_list()["comment"]
            check(
                "item-x" in html and "explicit-grant" in html and "forbidden" not in html,
                f"{peer.name}: bad item permissions",
            )


def test_pending_access(server):
    """Downgrading a member must neither publish nor erase their local edits."""
    with clients(server, "bob") as (owner, member):
        member.post(checklist(item("new", "pending issue", "pending memo")))
        member.post(progress(member.name, "pending report"))
        member.request("PATCH", f"/tasks/{member.task_id}", {"title": "pending title"})

        def verify_edits(peer):
            task = peer.request("GET", f"/tasks/{peer.task_id}")
            check(task["title"] == "pending title", f"{peer.name}: lost unsent title")
            html = peer.current_list()["comment"]
            for text in ("pending issue", "pending memo"):
                check(html.count(text) == 1, f"{peer.name}: expected one {text}")
            history = peer.history()
            for text in ('data-item-id="new"', "pending report"):
                check(sum(text in c for c in history) == 1, f"{peer.name}: expected one {text}")

        snapshot = owner.folder / "actors" / member.name / (member.state["device_id"] + ".json")
        # Preserved rows may follow the other nodes when the snapshot is rebuilt.
        def shared_tasks():
            return sorted(read_json(snapshot)["tasks"], key=lambda row: row["node_id"])

        published = shared_tasks()

        def verify_withheld():
            member.sync(pending=True)
            verify_edits(member)
            check(shared_tasks() == published, "read-only edits reached teamData")

        change_access(owner, member, "root", False)
        verify_withheld()
        member.stop()
        member.start()
        verify_withheld()
        owner.sync()
        original = owner.request("GET", f"/tasks/{owner.task_id}")
        check(original["title"] == "Shared" and not owner.history(), "read-only edits published")

        change_access(owner, member, "root", True)
        exchange(member, owner)
        verify_edits(owner)
        verify_edits(member)


def test_revoked_access(server):
    """Exercise first import and subsequent revoke/restore on an existing device."""
    with clients(server, "bob") as (owner, member):
        picture = pixel((20, 20, 120))
        photo = owner.upload(picture)
        owner.post(checklist(item("x", "restricted issue", photo), item("y", "public issue")))
        child = owner.state["bindings"][0]["node_tasks"]["child"]
        report = progress(owner.name, "child report")
        owner.request("POST", f"/tasks/{child}/comments", {"comment": report})
        owner.sync()
        child_id = member.state["bindings"][0]["node_tasks"]["child"]

        def grant(allowed):
            for target in ("root/outstanding/x", "child"):
                change_access(owner, member, target, allowed, readable=allowed)

        def verify_hidden(peer):
            result = peer.sync()
            binding, = result["bindings"]
            check(binding["task_ids"] == [peer.task_id], "hidden task exposed in team status")
            targets = {(t["node_id"], t.get("outstanding_id")) for t in binding["permission_targets"]}
            check(targets == {("root", None), ("root", "y")}, "incorrect permission targets")
            for notice in result["notifications"]:
                check(notice.get("node_id") != "child", "child notice leaked")
            check("public issue" in peer.current_list()["comment"], "visible item disappeared")
            history = peer.history()
            check(sum('data-item-id="y"' in c for c in history) == 1, "missing visible activity")
            for text in ("restricted issue", 'data-item-id="x"'):
                check(not any(text in c for c in history), f"hidden item leaked: {text}")
            task = peer.request("GET", f"/tasks/{peer.task_id}")
            check(not task.get("attachments"), "hidden image still listed")

        def verify_visible(peer):
            node = peer.state["bindings"][0]["node_tasks"]["child"]
            check(peer.request("GET", f"/tasks/{node}")["title"] == "Child", "wrong child")
            reports = peer.request("GET", f"/tasks/{node}/comments")["items"]
            check(sum("child report" in c["comment"] for c in reports) == 1, "wrong child history")
            history = peer.history()
            count = sum('data-item-id="x"' in c for c in history)
            check(count == 1, f"{peer.name}: wrong restored activity count: {count}")
            html = peer.current_list()["comment"]
            for text in ("restricted issue", "public issue"):
                check(html.count(text) == 1, f"{peer.name}: expected one {text}")
            task = peer.request("GET", f"/tasks/{peer.task_id}")
            check(len(task.get("attachments") or []) == 1, "wrong attachment count")
            return peer.check_image(html, picture)

        grant(False)
        verify_hidden(member)
        member.request("GET", f"/tasks/{child_id}", status=404)
        # A second device for the same recipient must not materialize the child at all.
        fresh = Peer(server, member.root / "another-device", member.name)
        try:
            fresh.start()
            fresh.project = fresh.request("POST", "/projects", {"title": "Fresh"})["id"]
            fresh.import_from(owner)
            verify_hidden(fresh)
            nodes = fresh.state["bindings"][0]["node_tasks"]
            check(set(nodes) == {"root"}, "hidden child imported")
        finally:
            fresh.stop()

        grant(True)
        member.sync()
        path = verify_visible(member)
        grant(False)
        verify_hidden(member)
        member.request("GET", f"/tasks/{child_id}", status=404)
        member.request("GET", path, status=404)
        member.stop()
        member.start()
        member.request("GET", f"/tasks/{child_id}", status=404)
        member.request("GET", path, status=404)
        verify_hidden(member)
        owner.sync()
        verify_visible(owner)

        grant(True)
        exchange(member, owner)
        check(verify_visible(member) == path, "restoring access replaced the original image")
        check(member.state["bindings"][0]["node_tasks"]["child"] == child_id, "child ID changed")
        verify_visible(owner)


def test_notice_access(server):
    """An archive is not an alternate route to a revoked task."""
    with clients(server, "bob") as (owner, member):
        child = owner.state["bindings"][0]["node_tasks"]["child"]
        owner.request("POST", f"/tasks/{child}/comments", {"comment": progress(owner.name, "child report")})
        owner.sync()
        child_notice, = member.sync()["notifications"]
        member.request("POST", "/tasktrace/team/notifications/delete", {"ids": [child_notice["id"]]})
        history = "/tasktrace/notifications/history"
        check(len(member.request("GET", history)) == 1, "missing archived notice")
        owner.post(checklist(item("x", "private issue")))
        owner.sync()
        notice, = member.sync()["notifications"]
        check(notice.get("comment_id"), "item notice lost its target")
        for allowed in (False, True):
            for key in ("child", "root/outstanding/x"):
                change_access(owner, member, key, allowed, readable=allowed)
            result = member.sync()
            archived = member.request("GET", history)
            check(len(archived) == int(allowed), "archived task visibility mismatch")
            check(len(result["notifications"]) == int(allowed), "item notice visibility mismatch")
            if allowed:
                check(result["notifications"][0]["id"] == notice["id"], "notice replaced")
                check(archived[0]["team"]["id"] == child_notice["id"], "archive replaced")


def test_conflicts(server):
    with clients(server, "bob") as (owner, member):
        owner.post(checklist(item("x", "old-x"), item("y", "old-y")))
        owner.sync()
        member.sync()
        # Both participants edit the same two rows before either syncs.
        for peer in (owner, member):
            name = peer.name
            peer.replace_list("old-x", name + "-x")
            peer.replace_list("old-y", name + "-y")
            peer.replace_list("</ul>", item(name, "new-" + name) + "</ul>")
        owner.sync()
        conflicts = member.sync(conflicts=2)["conflicts"]
        by_field = {row["field"]: row for row in conflicts}
        check(set(by_field) == {"outstanding:x", "outstanding:y"}, "wrong fields in conflict")

        def choice(key, name):
            conflict = by_field["outstanding:" + key]
            value, = [opt["value"] for opt in conflict["options"] if name + "-" + key in opt["value"]]
            return dict(conflict_id=conflict["id"], value=value)

        def resolve(*selections, status=201):
            body = dict(share_id=owner.share, resolutions=selections)
            return member.request("POST", RESOLVE, body, status=status)

        x, y = choice("x", owner.name), choice("y", member.name)
        change_access(owner, member, "root/outstanding/x", False)
        resolve(y, x, status=403)
        check(len(member.state["bindings"][0]["conflicts"]) == 2, "forbidden batch partially applied")
        change_access(owner, member, "root/outstanding/x", True)
        remaining, = resolve(x)["conflicts"]
        check(remaining["id"] == y["conflict_id"], "wrong conflict remained")
        check(not resolve(y)["conflicts"], "second resolution did not clear conflicts")
        exchange(owner, member)
        for peer in (owner, member):
            html = peer.current_list()["comment"]
            for text in ("alice-x", "bob-y", "new-alice", "new-bob"):
                check(html.count(text) == 1, f"{peer.name}: lost or duplicated {text}")
            check("bob-x" not in html and "alice-y" not in html, "rejected values resurfaced")


def test_partial_append_overlap(server):
    """An offline draft repeats an already published paragraph before a new one."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        original = "<p>Original</p><p>Detail</p>"
        published = original + "<p>Same</p>"
        later = published + "<p>Extra</p>"
        change_task(owner, description=original)
        owner.post(checklist(item("entry", "Heading", "Original</p><p>Detail")))
        exchange(*peers)
        change_task(owner, description=published)
        owner.replace_list(original, published)
        owner.sync()
        reviewer.sync()
        change_task(writer, description=later)
        writer.replace_list(original, later)
        writer.sync()
        exchange(*reversed(peers))
        for peer in peers:
            check_task(peer, description=later)
            entry, = task_entries(peer, peer.task_id)
            check(later in entry and entry.count("Same") == 1, f"{peer.name}: repeated shared text")


def test_description_after_review(server):
    """A later edit on an offline device must not reopen its reviewed change."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        original = "<p>Original</p><p>Middle</p><p>End</p>"
        change_task(owner, description=original)
        exchange(*peers)
        left = original.replace("Original", "Selected")
        right = original.replace("Original", "Other")
        change_task(owner, description=left)
        change_task(writer, description=right)
        owner.sync()
        writer.sync(conflicts=1)
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        addition = "<p>New after the review started</p>"
        change_task(writer, description=right + addition)
        resolve_choice(reviewer, conflict, left)
        writer.stop()
        writer.start()
        writer.sync()
        exchange(*peers)
        for peer in peers:
            check_task(peer, description=left + addition)


def test_parallel_shared_photos(server):
    """Image ids may coincide on different PCs. Keep each paragraph with its own photo."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        base = "<p>Overview</p><p>Detail</p>"
        photos = {owner.name: pixel((1, 110, 51)), writer.name: pixel((1, 40, 87))}
        change_task(owner, description=base)
        owner.post(checklist(item("entry", "Heading", "Overview</p><p>Detail")))
        exchange(*peers)
        for peer in (owner, writer):
            addition = f"<p>Added-{peer.name}{peer.upload(photos[peer.name])}</p>"
            change_task(peer, description=base + addition)
            peer.replace_list(base, base + addition)
        change_task(reviewer, description=base.replace("Overview", "Revised"))
        reviewer.replace_list("Overview", "Revised")
        for peer in peers:
            peer.sync()
        exchange(*reversed(peers))
        for cycle in range(2):
            exchange(*peers)
            for peer in peers:
                entry, = task_entries(peer, peer.task_id)
                for body in (entry, peer.request("GET", f"/tasks/{peer.task_id}")["description"]):
                    check("Revised" in body and "Overview" not in body, f"{peer.name}: reverted opening")
                    check(body.count("<img") == 2, f"{peer.name}: wrong image count")
                    for author, content in photos.items():
                        picture, = re.findall(f"Added-{author}(<img[^>]*>)", body)
                        peer.check_image(picture, content)
            if not cycle:
                reviewer.stop()
                reviewer.start()


def test_append_at_same_boundary(server):
    """Concurrently appended paragraphs must not hide each other or be replayed."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        base = "<p>Original</p>"
        change_task(owner, description=base)
        owner.post(checklist(item("entry", "Heading", "Original")))
        exchange(*peers)
        for peer in peers:
            draft = base + f"<p>Added-{peer.name}</p>"
            change_task(peer, description=draft)
            peer.replace_list(base, draft)
        exchange(*peers)
        exchange(*reversed(peers))
        for peer in peers:
            entry, = task_entries(peer, peer.task_id)
            for body in (entry, peer.request("GET", f"/tasks/{peer.task_id}")["description"]):
                for person in peers:
                    check(body.count(f"Added-{person.name}") == 1, f"{peer.name}: missing/duplicated append")


def test_appended_shared_paragraphs(server):
    """Changes to the original, a prefix and a suffix must each survive a later sync."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        base = "<p>A</p><p>B</p><p>C</p>"
        change_task(owner, description=base)
        owner.post(checklist(item("x", "Check", "placeholder").replace("<p>placeholder</p>", base)))
        exchange(*peers)
        middle = "<p>B</p>"
        for n, order in enumerate(permutations(peers)):
            lead, tail = f"<p>Intro{n}</p>", f"<p>More{n}</p>"
            revised = base.replace(middle, f"<p>B{n}</p>")
            middle = f"<p>B{n}</p>"
            for peer, draft in zip(peers, (lead + base, base + tail, revised)):
                change_task(peer, description=draft)
                peer.replace_list(base, draft)
            for peer in order:
                peer.sync()
            exchange(*reversed(order))
            base = lead + revised + tail
            for peer in peers:
                check_task(peer, description=base)
                check(peer.current_list()["comment"].count(base) == 1, f"{peer.name}: wrong note after independent insertions")


def test_overlapping_shared_paragraphs(server):
    """A choice about one paragraph must retain both authors' independent changes."""
    for owner_first in (True, False):
        with clients(server, "bob", "carol") as peers:
            owner, writer, reviewer = peers
            base = "<p>Opening</p><p>Old-left</p><p>Unchanged</p><p>Old-right</p>"
            change_task(owner, description=base)
            note = item("entry", "Heading", "placeholder").replace("<p>placeholder</p>", base)
            owner.post(checklist(note, item("keep", "Neighbor")))
            exchange(*peers)

            for peer, side in ((owner, "left"), (writer, "right")):
                draft = base.replace("Opening", "Choice-" + side).replace("Old-" + side, "New-" + side)
                change_task(peer, description=draft)
                peer.replace_list(base, draft)
            first, second = (owner, writer) if owner_first else (writer, owner)
            first.sync()
            second.sync(conflicts=2)
            conflicts = reviewer.sync(conflicts=2)["conflicts"]
            expected = {"description": "left", "outstanding:entry": "right"}
            check({c["field"] for c in conflicts} == set(expected), "unexpected paragraph conflicts")
            choices = []
            for conflict in conflicts:
                side = expected[conflict["field"]]
                options = [o["value"] for o in conflict["options"]]
                check(len(options) == 2 and all(sum("Choice-" + s in v for v in options) == 1
                                              for s in ("left", "right")), "missing competing paragraph")
                selected, = [v for v in options if "Choice-" + side in v]
                choices.append(dict(conflict_id=conflict["id"], value=selected))
            result = reviewer.request("POST", RESOLVE, dict(share_id=owner.share, resolutions=choices), status=201)
            check(not result["conflicts"], "combined review left unresolved choices")

            merged = base.replace("Old-", "New-")
            for _ in range(2):
                exchange(*peers)
                for peer in peers:
                    check_task(peer, description=merged.replace("Opening", "Choice-left"))
                    entry, = task_entries(peer, peer.task_id)
                    check(merged.replace("Opening", "Choice-right") in entry,
                          f"{peer.name}: independent note paragraph lost after review: {entry}")
                    check("Neighbor" in peer.current_list()["comment"], "unrelated item lost")
            for conflict in conflicts:
                for option in conflict["options"]:
                    check(all(k in option["value"] for k in ("New-left", "New-right", "Unchanged")),
                          f'{conflict["field"]}: preview omitted an independent paragraph')


def test_append_during_title_review(server):
    """Choosing an item title preserves contributions made before and during review."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("entry", "Heading", "Old-A</p><p>Old-B")))
        exchange(*peers)
        for peer, letter in ((owner, "A"), (writer, "B")):
            peer.replace_list("Heading", "Title-" + letter)
            peer.replace_list("Old-" + letter, "New-" + letter)
            peer.sync(conflicts=int(peer is writer))
        reviewer.replace_list('data-progress="0"', 'data-progress="80"')
        first, = reviewer.sync(conflicts=1)["conflicts"]
        check(all("New-A" in option["value"] and "New-B" in option["value"] for option in first["options"]),
              "an independent edit was missing before the append")
        reviewer.replace_list("</aside>", "<p>Added</p></aside>")
        updated, = reviewer.sync(conflicts=1)["conflicts"]
        values = [updated["base"], *[v["value"] for v in updated["options"]]]
        expected = ("New-A", "New-B", "Added", 'data-progress="80"')
        check(all(all(v.count(t) == 1 for t in expected) for v in values), "choice rolled back an independent edit")
        resolve_choice(reviewer, updated, next(v for v in values if "Title-A" in v))
        reviewer.stop()
        reviewer.start()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html, = task_entries(peer, peer.task_id)
                check(all(html.count(t) == 1 for t in (*expected, "Title-A")),
                      f"{peer.name}: lost an independent edit after the title decision")


def test_independent_shared_paragraphs(server):
    """Edits to separate paragraphs have independent values even on the same task."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        base = "<p>Old-A</p><p>Old-B</p><p>Old-C</p><p>Old-D</p>"
        change_task(owner, description=base)
        owner.post(checklist(item("x", "Check", "placeholder").replace("<p>placeholder</p>", base)))
        exchange(*peers)
        edits = (("A", "D"), ("B",), ("C",))
        for n, order in enumerate(permutations(peers)):
            previous = "Old-" if n == 0 else f"Round-{n}-"
            for peer, letters in zip(peers, edits):
                draft = base
                for letter in letters:
                    draft = draft.replace(previous + letter, f"Round-{n + 1}-" + letter)
                change_task(peer, description=draft)
                peer.replace_list(base, draft)
            for peer in order:
                peer.sync()
            exchange(*reversed(order))
            base = base.replace(previous, f"Round-{n + 1}-")
            for peer in peers:
                check_task(peer, description=base)
                html = peer.current_list()["comment"]
                check(html.count(base) == 1 and previous not in html, f"{peer.name}: lost or duplicated a note edit")

        # Two writers really edited the same paragraph. Neither edit is safe to select.
        for peer in (owner, writer):
            draft = base.replace("Round-6-B", f"Choice-{peer.name}")
            change_task(peer, description=draft)
            peer.replace_list(base, draft)
        owner.sync()
        choices = writer.sync(conflicts=2)["conflicts"]
        check({c["field"] for c in choices} == {"description", "outstanding:x"}, "missing genuine conflicts")
        for conflict in choices:
            values = [opt["value"] for opt in conflict["options"]]
            check(len(values) == 2 and all(any("Choice-" + p.name in value for value in values)
                                           for p in (owner, writer)), "incorrect paragraph choices")


def test_multi_writer_order(server):
    """Repeat independent writes from the same base in all six publication orders."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("one", "Entry0", "Memo0")))
        exchange(*peers)
        reports = set()
        for i, order in enumerate(permutations(peers), 1):
            title = f"Phase {i}"
            status = "doing" if i % 2 else "hold"
            description = f"<p>Detail {i}</p>"
            change_task(owner, title=title)
            change_task(writer, status=status)
            change_task(reviewer, description=description)
            owner.replace_list(f"Entry{i - 1}", f"Entry{i}")
            writer.replace_list(f"Memo{i - 1}", f"Memo{i}")
            reviewer.replace_list(f'data-progress="{(i - 1) * 10}"', f'data-progress="{i * 10}"')
            for peer in peers:
                report = f"report-{peer.name}-{i}"
                reports.add(report)
                peer.post(progress(peer.name, report))

            for peer in order:
                peer.sync()
            for peer in reversed(order):
                peer.sync()

            for peer in peers:
                check_task(peer, title=title, status=status, description=description)
                html = peer.current_list()["comment"]
                expected = (f"Entry{i}", f"Memo{i}", f'data-progress="{i * 10}"')
                check(all(html.count(text) == 1 for text in expected), f"{peer.name}: item lost in round {i}")
                history = peer.history()
                for report in reports:
                    check(
                        sum(report in row for row in history) == 1,
                        f"{peer.name}: missing or duplicated {report} in round {i}",
                    )


def test_shared_title_picture(server):
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("entry", "Original", "note")))
        exchange(*peers)
        picture = pixel((128, 23, 10))
        owner.replace_list("Original", "Renamed")
        writer.replace_list("Original", "Original" + writer.upload(picture))
        reviewer.replace_list("note</p>", "Updated</p>")
        exchange(*peers)
        exchange(*reversed(peers))
        for peer in peers:
            row, = task_entries(peer, peer.task_id)
            check("Renamed" in row and "Original" not in row and "Updated" in row, f"{peer.name}: bad title or note")
            peer.check_image(row, picture)


def test_shared_note_photo_edits(server):
    """Merge distinct photo slots, but require a decision for different replacements of A."""
    pictures = {letter: pixel((10 + n * 20, 125, 66)) for n, letter in enumerate("ABCD")}
    layouts = {
        "top": "Caption</p>{}<p>Footer",
        "paragraph": "Caption</p><p>{}</p><p>Footer",
        "inline": "Caption{}Footer",
    }
    # Alice, Bob, expected result after choosing Bob's replacement for A.
    edits = {"remove": ("B", "ABC", "BC"), "replace": ("CB", "AD", "CD"), "review": ("CB", "DB", "DB")}

    def draft(tags, writer=None):
        records = []
        for name, layout in layouts.items():
            for action, changes in edits.items():
                key = f"{name}-{action}"
                images = "".join(tags[k] for k in ("AB" if writer is None else changes[writer]))
                records.append(item(key, key, layout.format(images)))
        return checklist(*records)

    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(draft({k: owner.upload(pictures[k]) for k in "AB"}))
        exchange(*peers)
        for i, peer in enumerate((owner, writer)):
            original = peer.current_list()["comment"]
            tags = dict(zip("AB", re.findall(r"<img\b[^>]*>", original)[:2]))
            for k in ("C" if i == 0 else "DC"):
                tags[k] = peer.upload(pictures[k])
            peer.replace_list(original, draft(tags, i))

        owner.sync()
        writer.request("POST", SYNC)
        conflicts = reviewer.sync(conflicts=len(layouts))["conflicts"]
        check({row["field"] for row in conflicts} == {f"outstanding:{name}-review" for name in layouts},
              "only competing replacements should need review")
        selections = []
        hashes = {hashlib.sha256(data).hexdigest(): k for k, data in pictures.items()}
        for row in conflicts:
            choices = {}
            for option in row["options"]:
                keys = re.findall(r"tasktrace-team-attachment:([a-f0-9]{64})", option["value"])
                choices["".join(hashes[key] for key in keys)] = option["value"]
            check(set(choices) == {"CB", "DB"}, f"incorrect photo choices {list(choices)}")
            selections.append(dict(conflict_id=row["id"], value=choices["DB"]))
        body = dict(share_id=owner.share, resolutions=selections)
        check(not reviewer.request("POST", RESOLVE, body, status=201)["conflicts"], "photo conflict persisted")

        for cycle in range(2):
            exchange(*reversed(peers))
            for peer in peers:
                html = peer.current_list()["comment"]
                for name in layouts:
                    for action, changes in edits.items():
                        key = f"{name}-{action}"
                        note, = re.findall(f'<li [^>]*data-id="{key}"[^>]*>.*?<aside[^>]*>(.*?)</aside>', html, re.S)
                        images = re.findall(r"<img\b[^>]*>", note)
                        check(len(images) == 2 and note.index("Caption") < note.index(images[0])
                              and note.index(images[-1]) < note.index("Footer"), f"{peer.name}: wrong layout {key}")
                        for tag, letter in zip(images, changes[2]):
                            peer.check_image(tag, pictures[letter])
            if not cycle:
                for peer in peers:
                    peer.stop()
                    peer.start()


def test_shared_gallery_rounds(server):
    """Two additions to an empty gallery, a late rename, and one later deletion."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("entry", "<p>Old</p>", "Memo")))
        exchange(*peers)
        images = [pixel((44, 66, 21)), pixel((21, 77, 99))]
        for p, picture in zip(peers, images):
            p.replace_list("<p>Old</p>", "<p>Old</p><p>" + p.upload(picture) + "</p>")
        reviewer.replace_list("Old", "New")
        owner.sync()
        writer.sync()
        exchange(*reversed(peers))
        for p in peers:
            row, = task_entries(p, p.task_id)
            check("New" in row and "Old" not in row, f"{p.name}: missed rename")
            tags = re.findall(r"<img[^>]+>", row)
            check(len(tags) == 2, f"{p.name}: wrong photo count")
            data = [p.request("GET", re.search(r"/api/v[12](/tasks/\d+/attachments/\d+)", tag)[1]) for tag in tags]
            check(set(data) == set(images), f"{p.name}: wrong photo content")
        before, = task_entries(owner, owner.task_id)
        existing = re.findall(r"<p><img[^>]+></p>", before)
        owner.replace_list(existing[0], "")
        writer.replace_list("New", "Next")
        exchange(*peers)
        exchange(*reversed(peers))
        for p in peers:
            row, = task_entries(p, p.task_id)
            check("Next" in row and row.count("<img") == 1, f"{p.name}: earlier add replayed or removed rename")


def test_item_parallel_fields(server):
    """Merge edits to the same row even when image IDs differ between devices."""
    body_png, note_png = pixel((40, 80, 100)), pixel((140, 20, 60))
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("one", "Original", "memo")))
        exchange(*peers)
        owner.replace_list("Original", "Edited body" + owner.upload(body_png))
        writer.replace_list("memo", "Edited note" + writer.upload(note_png))
        reviewer.replace_list('data-progress="0"', 'data-progress="80"')

        # All edits start from the same version. A second round must not undo
        # an earlier merge or confuse two different authors' attachment IDs.
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check(html.count("<li ") == 1 and 'data-id="one"' in html, f"{peer.name}: wrong row")
                check('data-progress="80"' in html, f"{peer.name}: lost manual progress")
                body, marker, note = html.partition("<aside ")
                check(
                    marker and 'data-tasktrace-outstanding-note="true"' in note,
                    f"{peer.name}: missing note",
                )
                check(
                    body.count("Edited body") == 1 and note.count("Edited note") == 1,
                    f"{peer.name}: lost or duplicated an edit",
                )
                peer.check_image(body, body_png)
                peer.check_image(note, note_png)


def test_undo_task_paragraphs(server):
    """Reverting one paragraph must not reset a later edit to another paragraph."""
    base = "<p>Intro</p><p>Middle</p><p>End</p>"
    with clients(server, "bob") as peers:
        for writer, other in (peers, peers[::-1]):
            change_task(writer, description=base)
            exchange(*peers)
            path = f"/tasks/{writer.task_id}"
            writer.request("PATCH", path, {"description": base.replace("Intro", "Draft")}, undo=True)
            step = writer.request("GET", "/tasktrace/undo")["id"]
            revised = base.replace("End", "Revised end")
            change_task(other, description=revised)
            exchange(*peers)
            writer.request("POST", "/tasktrace/undo", {"id": step})
            exchange(*peers)
            for peer in peers:
                check(peer.request("GET", f"/tasks/{peer.task_id}")["description"] == revised,
                      f"{peer.name}: reversing a paragraph lost a different edit")

            writer.request("PATCH", path, {"description": revised.replace("Intro", "Local")}, undo=True)
            step = writer.request("GET", "/tasktrace/undo")["id"]
            exchange(*peers)
            competing = revised.replace("Intro", "Peer")
            change_task(other, description=competing)
            exchange(*peers)
            writer.request("POST", "/tasktrace/undo", {"id": step}, status=409)
            check(writer.request("GET", path)["description"] == competing, "undo overwrote a competing edit")


def test_offline_edit_after_addition_undo(server):
    """A peer who edited an addition before seeing its undo can recover the edit."""
    for member_first in (False, True):
        with clients(server, "bob") as peers:
            owner, writer = peers
            owner.post(checklist(item("a", "Kept")))
            exchange(*peers)
            owner.replace_list("</ul>", item("b", "New", "Original note") + "</ul>", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            exchange(*peers)
            writer.replace_list("Original note", "Offline edit")
            owner.request("POST", "/tasktrace/undo", {"id": step})
            first, second = reversed(peers) if member_first else peers
            first.sync()
            for peer in (second, first, second):
                conflict, = peer.sync(conflicts=1)["conflicts"]
                check(conflict["field"] == "outstanding:b", "unrelated row marked disputed")
                check(any("Offline edit" in opt["value"] for opt in conflict["options"]),
                      f"{peer.name}: missing offline edit in undo conflict")
                check(peer.current_list()["comment"].count("Kept") == 1, "lost independent entry")


def test_undo_shared_checklist(server):
    """Undo only the affected entries, even when sync compacted or rebuilt the list."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        photo = pixel((11, 54, 208))
        owner.request("POST", owner.comments, {"comment": checklist(item("a", "Initial"))}, undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        writer.replace_list("</ul>", item("b", "Other") + "</ul>")
        exchange(*peers)
        owner.request("POST", "/tasktrace/undo", {"id": step})
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                body = peer.current_list()["comment"]
                check('data-id="a"' not in body and body.count("Other") == 1, "undo lost a sibling or revived an item")

        writer.replace_list("</ul>", item("c", "First", "Note") + "</ul>")
        exchange(*peers)
        writer.replace_list("First", "Draft", undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        reviewer.replace_list("Note", "Peer note" + reviewer.upload(photo))
        owner.replace_list("Other", "Revised")
        exchange(*peers)
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            text = peer.current_list()["comment"]
            check("Revised" in text and "First" in text and "Peer note" in text and "Draft" not in text,
                  f"{peer.name}: undo lost an independent edit")
            peer.check_image(text, photo)

        owner.replace_list("</ul>", item("d", "New") + "</ul>", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        writer.replace_list("New", "Newer")
        exchange(*peers)
        owner.request("POST", "/tasktrace/undo", {"id": step}, status=409)
        check("Newer" in owner.current_list()["comment"], "undo removed a peer's newer edit")

        # A checklist emptied by an update is removed by sync. A later add
        # has a different comment ID. The inverse must not create a second list.
        writer.replace_list(writer.current_list()["comment"], checklist(), undo=True)
        step = writer.request("GET", "/tasktrace/undo")["id"]
        exchange(*peers)
        reviewer.post(checklist(item("fresh", "Fresh")))
        exchange(*peers)
        writer.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            text = peer.current_list()["comment"]
            check(all(text.count(f'data-id="{key}"') == 1 for key in ("b", "c", "d", "fresh")),
                  f"{peer.name}: missing or duplicate item after restoring a compacted list")
            peer.check_image(text, photo)


def test_move_after_remote_parent_deletion(server):
    """A personal move under a sibling must stay editable if its remote parent is deleted."""
    with clients(server, "bob", "carol") as peers:
        owner, member, reviewer = peers
        sibling = owner.task("Sibling", owner.task_id)
        owner.sync()
        member.sync()
        reviewer.sync()
        mapping = owner.state["bindings"][0]["node_tasks"]
        node, = [key for key, value in mapping.items() if value == sibling]
        local = node_id(member, node)
        old_parent = node_id(member, "child")
        move_tree(member, local, old_parent)
        exchange(*peers)
        owner.request("DELETE", f'/tasks/{node_id(owner, "child")}', undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        leaf = member.task("Offline leaf", local)
        member.request("PATCH", f"/tasks/{local}", {"title": "Offline rename"})
        owner.sync()
        member.sync()
        exchange(*peers)
        member.request("GET", f"/tasks/{old_parent}", status=404)
        member.request("GET", f"/tasks/{leaf}")
        move_tree(member, local, old_parent, status=404)
        move_tree(member, local, 0)
        target = member.request("POST", "/projects", {"title": "Another project"})["id"]
        move_tree(member, local, 0, project=target)
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(*peers)
        for peer in peers:
            parent = node_id(peer, node)
            row = peer.request("GET", f"/tasks/{parent}")
            check(row["title"] == "Offline rename", "rename lost on local move")
            check(row["project_id"] == (target if peer is member else peer.project), "project changed")
            with closing(sqlite3.connect(peer.database.as_uri() + "?mode=ro", uri=True)) as db:
                rows = db.execute("SELECT other_task_id FROM task_relations WHERE task_id = ? "
                                  "AND relation_kind = 'parenttask'", (parent,)).fetchall()
                check(rows == ([] if peer is member else [(peer.task_id,)]), "personal parent leaked")
                leaves = db.execute("SELECT t.id FROM tasks t JOIN task_relations r ON r.task_id = t.id "
                                    "WHERE t.title = 'Offline leaf' AND t.deleted_at IS NULL AND t.project_id = ? "
                                    "AND r.relation_kind = 'parenttask' AND r.other_task_id = ?",
                                    (row["project_id"], parent)).fetchall()
                check(len(leaves) == 1, "offline child lost, duplicated or detached")


def test_incoming_task_preserves_local_schedule(server):
    """Project shared state without treating it as a local completion or clearing personal fields."""
    with clients(server, "bob") as (owner, member):
        def read(peer):
            return peer.request("GET", f"/tasks/{peer.task_id}")

        def patch(peer, **fields):
            peer.request("PATCH", f"/tasks/{peer.task_id}", fields)

        def personal(task):
            return {k: task[k] for k in ("reminders", "due_date", "start_date", "end_date", "repeat_mode",
                                         "repeat_after", "priority", "hex_color", "is_favorite")} | {
                "assignees": [user["id"] for user in task["assignees"] or []],
            }

        original = {}
        for index, peer in enumerate((owner, member)):
            day = f"2030-01-0{index + 3}"
            rule = dict(weekdays=[1, 4], startDate=day, endDate="2030-01-31", time="09:00", times={"4": "16:00"})
            patch(peer, start_date=day + "T11:00:00Z", end_date=day + "T13:00:00Z", due_date=day + "T12:00:00Z",
                  repeat_mode=1 if peer is owner else 0, is_favorite=True, hex_color=("be3344", "46ac48")[index],
                  assignees=[dict(id=read(peer)["created_by"]["id"])],
                  reminders=[dict(reminder=day + "T01:00:00Z", repeat_rule=json.dumps(rule)),
                             dict(reminder=day + "T11:00:00Z", relative_period=-3600, relative_to="due_date")])
            state = personal(read(peer))
            check(state["assignees"] and len(state["reminders"]) == 2 and state["is_favorite"], "local setup failed")
            original[peer] = state

        patch(member, title="Team edit")
        patch(owner, description="Owner edit")
        exchange(owner, member)
        for status in ("to-do", "done", "hold"):
            if status != "to-do":
                patch(member, status=status)
                member.sync()
                owner.sync()
                member.sync()
            for peer in (owner, member):
                task = read(peer)
                check(task["title"] == "Team edit" and task["description"] == "Owner edit", "lost shared fields")
                check(task["status"] == status and task["done"] == (status == "done"),
                      f"{peer.name}: incoming state retriggered a local recurrence")
                check(personal(task) == original[peer], f"{peer.name}: sync overwrote personal data at {status}")


def test_parallel_task_patches(server):
    """The test and update of a task must see the same revision, including within one second."""
    with clients(server, "bob") as peers, ThreadPoolExecutor(max_workers=2) as pool:
        for peer in peers:
            for task_id in (peer.task_id, peer.task("Private")):
                path = f"/tasks/{task_id}"
                for field in ("description", "title"):
                    for i in range(5):
                        before = peer.request("GET", path)
                        gate = threading.Barrier(2)

                        def write(key, value):
                            body = [{"op": "test", "path": "/" + key, "value": before[key]},
                                    {"op": "replace", "path": "/" + key, "value": value}]
                            gate.wait(timeout=10)
                            try:
                                peer.request("PATCH", path, body, content_type="application/json-patch+json")
                            except AssertionError as error:
                                if field == "title" and "HTTP 422 " in str(error):
                                    return False
                                raise
                            return True

                        title, other = f"First {field} {i}", f"Second {field} {i}"
                        pending = [pool.submit(write, "title", title), pool.submit(write, field, other)]
                        left, right = [job.result() for job in pending]
                        after = peer.request("GET", path)
                        if field == "title":
                            check(left != right and after["title"] == (title if left else other),
                                  f"{peer.name} {path}: two editors both changed the same title")
                        else:
                            check(after["title"] == title and after["description"] == other,
                                  f"{peer.name} {path}: concurrent successful patches lost an independent edit")


def test_task_patch_during_incoming_sync(server):
    """Hold local writes so an incoming sync competes with an open editor on the receiving PC."""
    with clients(server, "bob") as (owner, member), ThreadPoolExecutor(max_workers=2) as pool:
        path = f"/tasks/{member.task_id}"
        owner_path = f"/tasks/{owner.task_id}"
        before = member.request("GET", path)
        owner.request("PATCH", owner_path, {"title": "Owner change"})
        owner.sync()
        ops = [{"op": "test", "path": "/description", "value": before["description"]},
               {"op": "replace", "path": "/description", "value": "Member change"}]
        with closing(sqlite3.connect(member.database, timeout=3)) as hold:
            hold.execute("BEGIN IMMEDIATE")
            sync = pool.submit(member.sync)
            lock = owner.folder / ".tasktrace-write.lock"
            deadline = time.monotonic() + 1.5
            while time.monotonic() < deadline and not lock.exists() and not sync.done():
                time.sleep(0.01)
            check(lock.exists(), "member sync did not reach its shared-folder lock")
            time.sleep(0.08)
            local = pool.submit(member.request, "PATCH", path, ops, content_type="application/json-patch+json")
            time.sleep(0.19)
            hold.commit()
            sync.result()
            local.result()
        member.sync()
        owner.sync()
        for peer in (owner, member):
            record = peer.request("GET", f"/tasks/{peer.task_id}")
            check(record["title"] == "Owner change" and record["description"] == "Member change",
                  f"{peer.name}: incoming sync and a local patch did not preserve both changes")


def test_shared_editor_preconditions(server):
    """A stale task card cannot replace a reminder or complete the next monthly occurrence."""
    with clients(server, "bob") as peers:
        for peer in peers:
            path = f"/tasks/{peer.task_id}"

            def patch(checks, fields, status=None):
                body = [{"op": op, "path": "/" + key, "value": value}
                        for op, values in (("test", checks), ("replace", fields))
                        for key, value in values.items()]
                return peer.request("PATCH", path, body, status=status, content_type="application/json-patch+json")

            first = peer.request("GET", path)
            patch({"percent_done": first["percent_done"]}, {"percent_done": 0.7})
            patch({"percent_done": first["percent_done"]}, {"percent_done": 0.2}, status=422)
            reminder = {"reminder": "2030-01-03T12:00:00Z", "relative_to": "", "relative_period": 0}
            patch({"reminders": first["reminders"]}, {"reminders": [reminder]})
            patch({"reminders": first["reminders"]}, {"reminders": []}, status=422)
            patch({}, {"due_date": "2030-01-04T12:00:00Z", "repeat_mode": 1, "repeat_after": 0})
            before = peer.request("GET", path)
            check(before["percent_done"] == 0.7 and len(before["reminders"]) == 1, "stale task field overwrote a newer edit")
            check(before["repeat_mode"] == 1 and not before["repeat_after"], "monthly setup failed")
            occurrence = {"status": before["status"], "done_at": before["done_at"]}
            patch(occurrence, {"status": "done"})
            after = peer.request("GET", path)
            check(not after["done"] and after["due_date"] != before["due_date"], "monthly task did not advance")
            patch(occurrence, {"status": "done"}, status=422)
            latest = peer.request("GET", path)
            check(after["due_date"] == latest["due_date"] and after["reminders"] == latest["reminders"],
                  "a stale second click advanced a monthly task twice")


def test_item_concurrent_completion(server):
    """Two people checking the same item must agree despite clock differences."""
    with clients(server, "bob") as peers:
        peers[0].post(checklist(item("one", "Complete once")))
        exchange(*peers)
        times = ("2026-12-10T10:00:00Z", "2026-12-10T10:00:09Z")
        for peer, stamp in zip(peers, times):
            peer.replace_list(
                'data-id="one"', f'data-id="one" data-done="true" data-completed-at="{stamp}"'
            )
        observed = set()
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check('data-done="true"' in html, f"{peer.name}: lost completion")
                stamp, = re.findall(r'data-completed-at="([^"]+)"', html)
                check(stamp in times, f"{peer.name}: unexpected completion date {stamp}")
                observed.add(stamp)
        check(len(observed) == 1, "completion timestamps did not converge")


def change_task(peer, **fields):
    peer.request("PATCH", f"/tasks/{peer.task_id}", fields)


def check_task(peer, **fields):
    task = peer.request("GET", f"/tasks/{peer.task_id}")
    for key, expected in fields.items():
        check(task[key] == expected, f"{peer.name}: expected {key}={expected!r}, got {task[key]!r}")


def expect_title_conflict(peer, left, right):
    conflict, = peer.sync(conflicts=1)["conflicts"]
    check(conflict["field"] == "title", "expected a title conflict")
    values = {opt["value"] for opt in conflict["options"]}
    check(values == {left, right}, f"{peer.name}: wrong title choices {values!r}")
    return conflict


def competing_titles(owner, member):
    change_task(owner, title="First title")
    change_task(member, title="Second title")
    owner.sync()
    return expect_title_conflict(member, "First title", "Second title")


def resolve_choice(member, conflict, value):
    choice = dict(conflict_id=conflict["id"], value=value)
    body = dict(share_id=conflict["share_id"], resolutions=[choice])
    result = member.request("POST", RESOLVE, body, status=201)
    check(not result["conflicts"], "conflict resolution failed")


def test_stale_resolution(server):
    """Only the reviewed versions can be resolved, even before the next poll."""
    def submit(peer, conflict, value, expected=409):
        body = dict(share_id=conflict["share_id"], resolutions=[dict(conflict_id=conflict["id"], value=value)])
        response = peer.request("POST", RESOLVE, body, status=expected)
        if expected == 409:
            check(response.get("code") == 4099, "wrong stale resolution error")

    with clients(server, "bob", "carol") as peers:
        owner, member, late = peers
        change_task(late, title="Third title")
        stale = competing_titles(owner, member)
        latest, = late.sync(conflicts=1)["conflicts"]
        late.stop()
        submit(member, stale, "Second title")
        # A published edit must stay selectable even when its writer is offline.
        for peer in (owner, member):
            conflict, = peer.sync(conflicts=1)["conflicts"]
            check(conflict["id"] == latest["id"], "not reviewing the same set of versions")
            check({opt["value"] for opt in conflict["options"]} ==
                  {"First title", "Second title", "Third title"}, "missing third choice")
        change_task(owner, description="<p>Independent change</p>")
        owner.sync(conflicts=1)
        resolve_choice(member, conflict, "Third title")
        submit(owner, latest, "First title")
        late.start()
        exchange(*peers)
        for peer in peers:
            check_task(peer, title="Third title", description="<p>Independent change</p>")

    with clients(server, "bob") as (owner, member):
        competing_titles(owner, member)
        old, = owner.sync(conflicts=1)["conflicts"]
        change_task(member, title="First title")
        member.sync()
        submit(owner, old, "Second title")
        exchange(owner, member)
        for peer in (owner, member):
            check_task(peer, title="First title")


def test_simultaneous_resolutions(server):
    """The share lock admits exactly one choice for a given conflict."""
    with clients(server, "bob") as peers:
        owner, member = peers
        competing_titles(owner, member)
        conflict, = owner.sync(conflicts=1)["conflicts"]
        gate = threading.Barrier(2)

        def choose(peer, text):
            choice = dict(conflict_id=conflict["id"], value=text)
            body = dict(share_id=conflict["share_id"], resolutions=[choice])
            gate.wait(timeout=10)
            try:
                peer.request("POST", RESOLVE, body, status=201)
            except AssertionError as err:
                if "HTTP 409 " not in str(err):
                    raise
                return None
            return text

        with ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(choose, peers, ("First title", "Second title")))
        winner, = [value for value in results if value]
        exchange(*peers)
        for peer in peers:
            check_task(peer, title=winner)


def test_nested_children_on_restore(server):
    """Remote children must not detach when another user deletes the parent."""
    def parent(peer):
        return peer.state["bindings"][0]["node_tasks"]["child"]

    def children(peer):
        with closing(sqlite3.connect(peer.database.as_uri() + "?mode=ro", uri=True)) as db:
            return db.execute(
                "SELECT t.id, t.title, t.deleted_at IS NOT NULL OR t.task_trace_hidden_by <> 0, r.other_task_id "
                "FROM tasks t LEFT JOIN task_relations r ON r.task_id = t.id AND r.relation_kind = 'parenttask' "
                "WHERE t.project_id = ? AND t.title LIKE 'Nested-%'", (peer.project,),
            ).fetchall()

    for order in ((0, 1, 2), (1, 2, 0), (2, 0, 1)):
        with clients(server, "bob", "carol") as peers:
            owner, bob, carol = peers
            for peer in (bob, carol):
                child = peer.task("Nested-" + peer.name, parent(peer))
                leaf = peer.task("Nested-leaf-" + peer.name, child)
                peer.request("POST", f"/tasks/{leaf}/comments",
                             {"comment": progress(peer.name, "Work by " + peer.name)})
            bob.request("PATCH", f"/tasks/{parent(bob)}", {"title": "Revised parent"})
            owner.request("DELETE", f"/tasks/{parent(owner)}", undo=True)
            step = owner.request("GET", "/tasktrace/undo")["id"]
            for index in order * 3:
                peers[index].sync()
            for peer in peers:
                for child_id, _, hidden, _ in children(peer):
                    check(hidden, f"{peer.name}: orphaned child")
                    peer.request("GET", f"/tasks/{child_id}", status=404)
            owner.request("POST", "/tasktrace/undo", {"id": step})
            for index in order * 4:
                peers[index].sync()
            for peer in peers:
                restored = children(peer)
                check(len(restored) == 4 and not any(row[2] for row in restored), "incomplete restore")
                by_title = {title: (task_id, parent_id) for task_id, title, _, parent_id in restored}
                check(peer.request("GET", f"/tasks/{parent(peer)}")["title"] == "Revised parent",
                      "restore lost a pending rename")
                for name in ("bob", "carol"):
                    child, ancestor = by_title["Nested-" + name]
                    leaf, direct = by_title["Nested-leaf-" + name]
                    check(ancestor == parent(peer) and direct == child, f"{peer.name}: wrong restored parent")
                    notes = peer.request("GET", f"/tasks/{leaf}/comments")["items"]
                    check(len(notes) == 1 and "Work by " + name in notes[0]["comment"], "lost leaf progress")


def test_resolution_after_task_removal(server):
    """A local delete races with a decision the other device already confirmed."""
    with clients(server, "bob") as (owner, member):
        conflict = competing_titles(owner, member)
        owner.request("DELETE", f"/tasks/{owner.task_id}", undo=True)
        step = owner.request("GET", "/tasktrace/undo")["id"]
        resolve_choice(member, conflict, "Second title")
        owner.sync()
        owner.sync()
        owner.request("POST", "/tasktrace/undo", {"id": step})
        exchange(owner, member)
        for peer in (owner, member):
            check_task(peer, title="Second title")


def test_title_conflict_persistence(server):
    with clients(server, "bob") as (owner, member):
        first = competing_titles(owner, member)
        check_task(member, title="Second title")
        for _ in range(2):
            pending, = member.sync(conflicts=1)["conflicts"]
            check(pending["id"] == first["id"], "pending conflict changed without edits")
            check_task(member, title="Second title")
        check_task(owner, title="First title")
        resolve_choice(member, first, "First title")
        exchange(owner, member)
        for peer in (owner, member):
            check_task(peer, title="First title")


def test_title_after_resolution(server):
    """An old resolution must not override a later edit or revive the conflict."""
    with clients(server, "bob", "carol") as peers:
        owner, member, _ = peers
        conflict = competing_titles(owner, member)
        resolve_choice(member, conflict, "Second title")
        exchange(*peers)
        for peer in peers:
            check_task(peer, title="Second title")

        change_task(owner, title="After resolution")
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="After resolution")


def test_repeated_status_change(server):
    """A new transition can match a previously acknowledged transition."""
    with clients(server, "bob") as (owner, member):
        def set_status(peer, status):
            change_task(peer, status=status, done=status == "done")
            check_task(peer, status=status)
            peer.sync()
            check_task(peer, status=status)

        set_status(owner, "done")
        set_status(owner, "to-do")
        # The member has not synced since the initial to-do state.
        set_status(member, "done")
        owner.sync()
        check_task(owner, status="done")
        set_status(owner, "to-do")
        exchange(owner, member)
        for peer in (owner, member):
            check_task(peer, status="to-do", done=False)


def test_item_conflict_independent_fields(server):
    """Choosing between competing titles must not discard unrelated fields."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, reviewer = peers
        owner.post(checklist(item("one", "Original", "Old note")))
        exchange(*peers)
        owner.replace_list("Original", "Title A")
        writer.replace_list("Original", "Title B")
        writer.replace_list("Old note", "Updated note")
        reviewer.replace_list('data-progress="0"', 'data-progress="80"')

        owner.sync()
        writer.sync(conflicts=1)
        conflict, = reviewer.sync(conflicts=1)["conflicts"]
        check(conflict["field"] == "outstanding:one", "wrong item conflict")
        choice, = [opt["value"] for opt in conflict["options"] if "Title A" in opt["value"]]
        resolve_choice(reviewer, conflict, choice)
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check(html.count("<li ") == 1 and 'data-id="one"' in html, f"{peer.name}: wrong item")
                body, _, note = html.partition("<aside ")
                check(body.count("Title A") == 1 and "Title B" not in body, f"{peer.name}: wrong title")
                check(
                    note.count("Updated note") == 1 and "Old note" not in note,
                    f"{peer.name}: resolution discarded the independent note",
                )
                check('data-progress="80"' in body, f"{peer.name}: resolution discarded progress")


def test_offline_title_after_resolution(server):
    """A peer with an unsent edit must get a new choice when it reconnects."""
    with clients(server, "bob", "carol") as peers:
        owner, member, offline = peers
        # Save while the share is reachable, then disconnect before publishing.
        change_task(offline, title="Offline title")
        offline.stop()
        first = competing_titles(owner, member)
        resolve_choice(member, first, "Second title")
        exchange(owner, member)
        check_task(owner, title="Second title")

        offline.start()
        pending = expect_title_conflict(offline, "Second title", "Offline title")
        check_task(offline, title="Offline title")
        resolve_choice(offline, pending, "Offline title")
        for _ in range(2):
            exchange(*peers)
            for peer in peers:
                check_task(peer, title="Offline title")


def test_repeated_title_conflict(server):
    """An old receipt cannot acknowledge a new, still disputed Y to X edit."""
    with clients(server, "bob") as (owner, member):
        original = "Shared"
        change_task(owner, title="Y")
        owner.sync()
        change_task(owner, title=original)
        owner.sync()
        # The member first publishes Y from the original title. The owner
        # imports it, then attempts Y -> original again while the member
        # has already changed Y to Z on the shared repository.
        change_task(member, title="Y")
        member.sync()
        owner.sync()
        check_task(owner, title="Y")
        change_task(member, title="Z")
        member.sync()
        change_task(owner, title=original)
        first = expect_title_conflict(owner, original, "Z")
        check_task(owner, title=original)
        pending = expect_title_conflict(owner, original, "Z")
        check(pending["id"] == first["id"], "old receipt invalidated the new conflict")
        check_task(owner, title=original)
        resolve_choice(owner, pending, original)
        exchange(owner, member)
        for peer in (owner, member):
            check_task(peer, title=original)


def remove_item(peer, key, *, undo=False):
    html = peer.current_list()["comment"]
    row, = re.findall(rf'<li [^>]*data-id="{re.escape(key)}"[^>]*>.*?</li>', html, re.S)
    peer.replace_list(row, "", undo=undo)


def test_removal_after_activity_cleanup(server):
    """The activity comment may be deleted before or after the first publication."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        for i, author in enumerate((owner, writer, owner, writer)):
            key = f"remove-{i}"
            entry = item(key, f"{key} title", "private memo")
            if i == 0:
                owner.post(checklist(item("keep", "Unrelated"), entry))
            else:
                owner.replace_list("</ul>", entry + "</ul>")
            exchange(*peers)
            remove_item(author, key)
            if i >= 2:
                author.sync()
            activity, = [
                row for row in author.rows()
                if f'data-item-id="{key}"' in row["comment"]
                and 'data-tasktrace-item-action="delete"' in row["comment"]
            ]
            author.request("DELETE", f'{author.comments}/{activity["id"]}', previous=activity["comment"])
            author.stop()
            author.start()
            author.sync()
            # The third client has not seen the deletion at all.
            check(key in late.current_list()["comment"], "missing stale copy")
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check(html.count("<li ") == 1 and "Unrelated" in html, f"{peer.name}: item resurrected")


def test_removal_and_undo(server):
    """Undo before publication, then undo after all devices received a removal."""
    with clients(server, "bob") as peers:
        owner, writer = peers
        owner.post(checklist(item("keep", "Unrelated"), item("one", "Restored", "memo")))
        exchange(*peers)
        for published in (False, True):
            remove_item(writer, "one", undo=True)
            if published:
                exchange(*peers)
                check("Restored" not in owner.current_list()["comment"], "removal did not publish")
            history = writer.request("GET", "/tasktrace/undo")
            check(history["id"] > 0, "absent undo step")
            writer.request("POST", "/tasktrace/undo", {"id": history["id"]})
            writer.stop()
            writer.start()
            exchange(*peers)
            for peer in peers:
                html = peer.current_list()["comment"]
                check(html.count("Restored") == html.count("memo") == 1, "undo lost item or note")
            with closing(sqlite3.connect(writer.database)) as db:
                pending = db.execute(
                    "SELECT count(*) FROM tasktrace_team_sync_checkpoints WHERE id LIKE 'item:%'"
                ).fetchone()[0]
                check(pending == 0, "undo retained a stale deletion")


def test_removal_after_writer_downgrade(server):
    """Access changes cannot undo a deletion committed with write permission."""
    with clients(server, "bob", "carol") as peers:
        owner, writer, late = peers
        owner.post(checklist(item("keep", "Unrelated"), item("one", "Remove")))
        exchange(*peers)
        remove_item(writer, "one")
        writer.sync()
        change_access(owner, writer, "root/outstanding/one", False)
        owner.sync()
        check("Remove" not in owner.current_list()["comment"], "downgrade restored removed item")
        late.replace_list("Remove", "Unsynced edit")
        conflict, = late.sync(conflicts=1)["conflicts"]
        check(conflict["field"] == "outstanding:one", "wrong delete/edit conflict")
        check(any(not opt["value"] for opt in conflict["options"]), "missing removal choice")
        check("Unsynced edit" in late.current_list()["comment"], "lost local edit")
        resolve_choice(late, conflict, "")
        exchange(*peers)
        for peer in peers:
            html = peer.current_list()["comment"]
            check(html.count("<li ") == 1 and "Unrelated" in html, f"{peer.name}: late edit resurfaced")


def test_mixed_quoted_history(server, legacy):
    """A peer that treats copied notes as lists must not tombstone their activity."""
    with clients(server, "bob", "carol") as peers:
        owner, older, writer = peers
        older.stop()
        older.server = legacy
        older.start()
        owner.post(checklist(
            item("entry", "Title", 'Memo<aside data-tasktrace-outstanding-note="true" hidden>Quoted</aside>'),
            item("other", "Neighbor"),
        ))
        for peer in (owner, writer, older, older, owner, writer):
            peer.sync()
        writer.replace_list("Title", "Revised")
        for peer in (writer, older, owner, older, writer, owner):
            peer.sync()
        for peer in peers:
            body = peer.current_list()["comment"]
            for part in ("Revised", "Neighbor", "Memo", "Quoted"):
                check(body.count(part) == 1, f"{peer.name}: lost or duplicated {part}")
            activity = [row for row in peer.history() if 'data-tasktrace-comment-type="item-activity"' in row]
            check(len(activity) == 3, f"{peer.name}: an old client dropped an activity")


def test_mixed_move_resolution(server, legacy):
    """A decision in the new location must retire either old-device option."""
    for selected in ("Earlier client", "Current client"):
        with clients(server, "bob", "carol") as peers:
            owner, older, newer = peers
            older.stop()
            older.server = legacy
            older.start()
            owner.post(checklist(item("entry", "Review", "Initial"), item("keep", "Keep")))
            exchange(*peers)
            older.replace_list("Initial", "Earlier client")
            newer.replace_list("Initial", "Current client")
            transfer(owner, owner.task_id, node_id(owner, "child"))
            owner.sync()
            # A client without item routes can still report a local conflict
            # here. It must retire it after receiving the user's decision.
            status = older.request("POST", SYNC)
            check(not status["bindings"][0].get("last_error"), "old client could not sync")
            newer.sync(conflicts=1)
            conflict, = owner.sync(conflicts=1)["conflicts"]
            check(conflict["node_id"] == "child" and conflict["field"] == "outstanding:entry",
                  "mixed-version review appeared at the obsolete location")
            options = [option["value"] for option in conflict["options"]]
            check(len(options) == 2 and all(options), "old client created an empty option")
            value, = [option for option in options if selected in option]
            owner.request("POST", RESOLVE, dict(
                share_id=owner.share, resolutions=[dict(conflict_id=conflict["id"], value=value)]
            ))
            for peer in (owner, newer, older, newer, owner, older, newer, owner):
                peer.sync()
                check(not task_entries(peer, peer.task_id), "old location came back after review")
                row, = task_entries(peer, node_id(peer, "child"))
                check(selected in row, "the losing version came back after review")


def main():
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("server", type=Path, help="Path to the local TaskTrace-server.exe")
    parser.add_argument("--legacy-server", type=Path, help="Optional older local TaskTrace-server.exe")
    args = parser.parse_args()
    if os.name != "nt":
        parser.error("This test uses the Windows portable server.")

    def require_local(path):
        if path.drive.startswith("\\\\") or ctypes.windll.kernel32.GetDriveTypeW(path.anchor) != 3:
            parser.error("The server and test folder must be on a local fixed disk.")

    def local_server(path):
        require_local(path.absolute())
        path = path.resolve()
        require_local(path)
        if path.name.lower() != "tasktrace-server.exe" or not path.is_file():
            parser.error("Supply an existing TaskTrace-server.exe.")
        return path

    server = local_server(args.server)
    legacy = local_server(args.legacy_server) if args.legacy_server else None
    require_local(BUILD.absolute())
    require_local(BUILD.resolve())
    if BUILD.resolve() != BUILD:
        parser.error("The test output directory must not redirect outside the source tree.")
    BUILD.mkdir(exist_ok=True)
    tests = (
        test_sqlite_writer,
        test_retry_outstanding_upload,
        test_images_and_restart,
        test_retry_published_child,
        test_retry_independent_identical_titles,
        test_retry_child_conflict,
        test_retry_failed_import,
        test_published_before_revocation,
        test_published_comment_access,
        test_reconnect_without_peer_snapshot,
        test_reconnect_after_source_disappears,
        test_reconnect_twice_same_route,
        test_overlapping_share_notifications,
        test_busy_share_retry,
        test_delete_pending_lock,
        test_share_personal_subtree,
        test_share_move_boundaries,
        test_subtree_undo_preserves_deleted_comments,
        test_same_poll_subtree_comment_removal,
        test_same_account_copied_data,
        test_same_account_legacy_copy,
        test_disconnect,
        test_comment_access,
        test_offline_comment_revert,
        test_concurrent_discussion_edits,
        test_concurrent_first_daily_revisions,
        test_item_edit_before_receiving_resolution,
        test_item_multiple_decisions_while_offline,
        test_reattached_image,
        test_referenced_again,
        test_shared_progress_references,
        test_shared_progress_deleted_reference,
        test_progress_multiple_removed_bases,
        test_repeated_daily_edits,
        test_concurrent_daily_revisions,
        test_parallel_daily_paragraphs,
        test_overlapping_daily_edits,
        test_offline_progress_after_deletion,
        test_deleted_progress_replay,
        test_separated_daily_paragraphs,
        test_archived_daily_progress,
        test_legacy_uncommitted_upload,
        test_published_standalone_file,
        test_move_while_deleted_and_edited,
        test_move_undo_edited,
        test_move_undo_superseded,
        test_multi_hop_move_permissions,
        test_move_delete_before_sync,
        test_undo_item_access,
        test_legacy_move_projection,
        test_undo_move_images,
        test_legacy_comment_after_downgrade,
        test_undo_last_move_and_unsaved_image,
        test_move_after_item_decision,
        test_move_reused_private_picture,
        test_pending_item_access,
        test_held_removal_during_review,
        test_held_item_visibility,
        test_parallel_writers_during_downgrade,
        test_move_after_routed_item_decision,
        test_multi_field_item_decision,
        test_item_edit_during_review,
        test_moved_item_partial_grants,
        test_deleted_destination_partial_grant,
        test_held_item_independent_move,
        test_held_item_relocated_grant,
        test_held_item_move_retry,
        test_move_scope_change,
        test_move_permissions,
        test_move_and_edit,
        test_concurrent_item_moves,
        test_interleaved_drags,
        test_canceled_drag_after_grant,
        test_concurrent_move_after_destination_removal,
        test_multiline_note_edits,
        test_multiline_published_note_pictures,
        test_hidden_branch_after_restore,
        test_move_under_new_parent_before_removal,
        test_owner_move_before_parent_removal,
        test_restore_after_local_project_move,
        test_adjacent_order_changes,
        test_order_after_access_change,
        test_block_order_after_access_change,
        test_order_hidden_neighbor,
        test_cancel_order_before_access_change,
        test_parallel_paired_pictures,
        test_item_inline_pictures_offline,
        test_notice_task_visibility,
        test_notice_writes_during_downgrade,
        test_private_move_visibility,
        test_partial_order_grants,
        test_pending_order_lost_neighbor,
        test_destination_order_during_transfer,
        test_notice_visible_bulk_actions,
        test_notice_live_history_access,
        test_notice_legacy_bulk_scope,
        test_notice_concurrent_actions,
        test_uneven_offline_progress,
        test_note_undo_after_review,
        test_daily_revision_partial_undo,
        test_note_lost_picture_gap,
        test_undo_reconnected_progress,
        test_superseded_progress_replay,
        test_shared_item_reminder_edits,
        test_legacy_missing_item_baseline,
        test_unverified_legacy_edits,
        test_legacy_checklist_rows,
        test_legacy_item_metadata,
        test_quoted_daily_identity,
        test_held_item_move_priorities,
        test_edits_during_removal,
        test_undo_cleared_description_after_review,
        test_restore_reviewed_removal,
        test_restore_with_different_removal_base,
        test_notice_withdrawn_discussion,
        test_grouped_daily_review,
        test_interrupted_resolution,
        test_note_ownership,
        test_nested_checklist_undo,
        test_review_title_photo,
        test_recompleted_item,
        test_direct_move_after_intermediate_decision,
        test_same_destination_priorities,
        test_unequal_shared_insertions,
        test_offline_revert_across_decisions,
        test_concurrent_agreement_after_neighbors_change,
        test_late_contributors,
        test_swapped_authors_during_review,
        test_soft_break_review_edges,
        test_revalidated_partial_review,
        test_independent_line_decisions,
        test_line_decision_with_late_edits,
        test_staggered_line_agreement,
        test_notifications_via_parent,
        test_notice_forwarded_edit,
        test_agree_after_task_completion,
        test_overlapping_gallery_uploads,
        test_staggered_line_edits,
        test_changed_line_with_photo,
        test_staggered_agreement,
        test_shared_edge_lines,
        test_review_shared_line_insertions,
        test_stale_description_lines,
        test_daily_edge_lines,
        test_agree_after_item_recheck,
        test_undo_first_gallery,
        test_shared_item_opaque_reminders,
        test_shared_line_changes,
        test_shared_daily_insertions,
        test_shared_discussion_insertions,
        test_edited_progress_deleted_reference,
        test_attachment_before_first_download,
        test_deleted_historical_picture,
        test_concurrent_daily_inline_changes,
        test_note_changes_during_review,
        test_note_changed_dispute,
        test_notice_interrupted_delivery,
        test_notice_same_account_edits,
        test_parallel_reorder_undo,
        test_undo_unpublished_transfer_after_edit,
        test_undo_transfer_after_sync,
        test_import_after_owner_reparent,
        test_edit_between_partial_reviews,
        test_staggered_daily_review,
        test_crossed_daily_review,
        test_partial_review_restart,
        test_task_changes_before_receiving_resolution,
        test_notice_batch,
        test_notice_retry,
        test_notice_during_resolution,
        test_reorder_and_undo_move,
        test_moved_item_conflict,
        test_move_image_round_trip,
        test_missing_actor_copy,
        test_attachment_permission_changes,
        test_move_to_new_child,
        test_destination_restricted_after_edit,
        test_cold_attachment_audit,
        test_corrupt_shared_attachment,
        test_corrupt_local_attachment,
        test_missing_actor_and_local_image,
        test_missing_task_and_moved_blob,
        test_conflict_with_damaged_duplicate,
        test_duplicate_local_blob_recovery,
        test_revoked_shared_repair,
        test_moved_image_partial_grant,
        test_undo_while_deletion_is_pending,
        test_undo_item_preserves_competing_edits,
        test_missing_local_file_metadata,
        test_deleted_private_move_image,
        test_missing_local_attachment_blob,
        test_missing_revoked_blob,
        test_item_access,
        test_pending_access,
        test_revoked_access,
        test_notice_access,
        test_conflicts,
        test_multi_writer_order,
        test_independent_shared_paragraphs,
        test_appended_shared_paragraphs,
        test_append_at_same_boundary,
        test_parallel_shared_photos,
        test_description_after_review,
        test_partial_append_overlap,
        test_overlapping_shared_paragraphs,
        test_append_during_title_review,
        test_shared_title_picture,
        test_shared_note_photo_edits,
        test_shared_gallery_rounds,
        test_item_parallel_fields,
        test_undo_task_paragraphs,
        test_offline_edit_after_addition_undo,
        test_undo_shared_checklist,
        test_move_after_remote_parent_deletion,
        test_incoming_task_preserves_local_schedule,
        test_parallel_task_patches,
        test_task_patch_during_incoming_sync,
        test_shared_editor_preconditions,
        test_item_concurrent_completion,
        test_stale_resolution,
        test_simultaneous_resolutions,
        test_nested_children_on_restore,
        test_resolution_after_task_removal,
        test_same_account_discussions,
        test_title_conflict_persistence,
        test_title_after_resolution,
        test_repeated_status_change,
        test_item_conflict_independent_fields,
        test_offline_title_after_resolution,
        test_repeated_title_conflict,
        test_removal_after_activity_cleanup,
        test_removal_and_undo,
        test_removal_after_writer_downgrade,
    )
    if legacy:
        print("Running test_mixed_quoted_history", flush=True)
        test_mixed_quoted_history(server, legacy)
        print("PASS test_mixed_quoted_history", flush=True)
        print("Running test_mixed_move_resolution", flush=True)
        test_mixed_move_resolution(server, legacy)
        print("PASS test_mixed_move_resolution", flush=True)
    for test in tests:
        print("Running", test.__name__, flush=True)
        test(server)
        print("PASS", test.__name__, flush=True)


if __name__ == "__main__":
    main()
