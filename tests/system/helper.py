"""What the tests on virtual machines share: a YourBook on "another computer",
which sets the machine up as a person would."""
import base64, http.cookiejar, json, re, subprocess, tempfile, time
import urllib.error, urllib.request

PORT = 14751  # leads to the machine's own 4751


class Computer:
    def __init__(self, yourbook, machine):
        self.machine = machine  # the running QEMU
        self.trouble = lambda: False  # says when waiting is of no use
        self.program = subprocess.Popen([yourbook, "run", "-no-tor", "-no-browser", "-home", tempfile.mkdtemp(), "-web", "127.0.0.1:14750",
                                         "-home-listen", "127.0.0.1:14752"], stdout=subprocess.PIPE, text=True)
        self.web = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
        for line in self.program.stdout:
            if found := re.search(r"http://\S+", line):
                self.web.open(found[0])
                break

    def call(self, path, body=None):
        data = None if body is None else json.dumps(body).encode()
        try:
            with self.web.open(urllib.request.Request("http://127.0.0.1:14750/api/" + path, data), timeout=60) as r:
                return json.load(r)
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{path}: {e.read().decode()}") from None

    def link(self, code):
        """Uses the first code. At home the box is found by asking the network; here it is told."""
        parts = json.loads(base64.urlsafe_b64decode(code.split(":")[1] + "=="))
        parts["addresses"] = [f"127.0.0.1:{PORT}"]
        code = "yourbook-home:" + base64.urlsafe_b64encode(json.dumps(parts).encode()).decode().rstrip("=")
        self.until("the system to start, and take the first code", lambda: self.call("link", {"code": code}) == {}, 400)

    def until(self, what, done, seconds=150):
        end, last = time.time() + seconds, None
        while time.time() < end:
            if self.machine.poll() is not None or self.trouble():
                raise SystemExit(f"the machine stopped while waiting for {what}")
            try:
                if result := done():
                    print("ok:", what, flush=True)
                    return result
            except (RuntimeError, OSError) as e:
                last = e
            time.sleep(1)
        for path in ("library", "page"):  # says what the box sees
            try:
                print(path, json.dumps(self.call(path))[:3000], flush=True)
            except (RuntimeError, OSError) as e:
                print(path, e, flush=True)
        raise SystemExit(f"waited too long for {what}: {last}")


def check(what, true):
    if not true:
        raise SystemExit("FAILED: " + what)
    print("ok:", what, flush=True)
